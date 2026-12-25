package main

// `acpcode-gateway --config <file> mcp-server list|put|delete [id]` (D-107): the Mac admin's way to
// keep the gateway's own MCP server list. `put` reads one JSON entry on stdin. Its secret values
// (header values, stdio arguments and environment values) go to the 0600 secrets file and are never
// printed. Nothing here starts a process, and the gateway reads the files again on each use, so a
// change needs no restart.

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"path/filepath"
	"time"

	"acpcode/gateway/internal/audit"
	"acpcode/gateway/internal/config"
	"acpcode/gateway/internal/mapping"
	"acpcode/gateway/internal/mcpservers"
	"acpcode/gateway/internal/server"
	"acpcode/gateway/internal/store"
	"acpcode/gateway/internal/upstream"
)

const mcpServerUsage = "Usage: acpcode-gateway --config <file> mcp-server list\n" +
	"       acpcode-gateway --config <file> mcp-server put < entry.json\n" +
	"       acpcode-gateway --config <file> mcp-server delete <id>\n" +
	"       acpcode-gateway --config <file> mcp-server sync [id]\n"

// maxEntryBytes bounds the JSON entry read on stdin, above the largest entry the list accepts.
const maxEntryBytes = 300 * 1024

func mcpServerCommand(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("mcp-server", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	configPath := fs.String("config", "", "config file")
	if err := fs.Parse(args); err != nil || *configPath == "" || fs.NArg() == 0 {
		fmt.Fprint(stderr, mcpServerUsage)
		return 2
	}
	rest := fs.Args()
	cfg, err := config.Load(*configPath)
	if err != nil {
		fmt.Fprintln(stderr, err.Error())
		return 1
	}
	lib := mcpservers.Open(cfg.StateDir)
	logger := audit.New(stderr)
	switch {
	case rest[0] == "list" && len(rest) == 1:
		list, err := lib.List()
		if err != nil {
			fmt.Fprintln(stderr, err.Error())
			return 1
		}
		return printJSON(stdout, stderr, map[string]any{"servers": list})
	case rest[0] == "put" && len(rest) == 1:
		data, err := io.ReadAll(io.LimitReader(stdin, mcpservers.MaxEntryBytes+1))
		if err != nil {
			fmt.Fprintln(stderr, "cannot read the entry on stdin")
			return 1
		}
		sub, err := mcpservers.ParseSubmitted(data)
		if err != nil {
			fmt.Fprintln(stderr, "the entry on stdin is not one JSON object, repeats a key, or has a field the list does not have")
			return 1
		}
		// The host command and the signed socket method share one lock and one plan (D-163). A change to
		// what runs forgets the server's rules first (FR-55), in the same locked step.
		txn, unlock, err := lib.Begin()
		if err != nil {
			fmt.Fprintln(stderr, err.Error())
			return 1
		}
		entry, err := server.ApplyMCPPut(txn, sub, func(id string) error {
			if !forgetRules(cfg, id, stderr) {
				return errForgetRules
			}
			return nil
		}, cfg.StateDir)
		unlock()
		if err != nil {
			if !errors.Is(err, errForgetRules) {
				fmt.Fprintln(stderr, err.Error())
			}
			return 1
		}
		logger.Log("mcp_server_put", audit.Fields{Reason: "id=" + entry.ID})
		return printJSON(stdout, stderr, mcpservers.Redact(entry))
	case rest[0] == "delete" && len(rest) == 2:
		id := rest[1]
		if !mcpservers.ValidID(id) {
			fmt.Fprint(stderr, mcpServerUsage)
			return 2
		}
		txn, unlock, err := lib.Begin()
		if err != nil {
			fmt.Fprintln(stderr, err.Error())
			return 1
		}
		_, known := txn.Full(id)
		if known && !forgetRules(cfg, id, stderr) {
			unlock()
			return 1
		}
		// The server's productivity mapping goes with it, even when the list no longer holds it (D-145).
		if err := mapping.Delete(mapping.Dir(cfg.StateDir), id); err != nil {
			unlock()
			fmt.Fprintln(stderr, "cannot delete the server's mapping")
			return 1
		}
		found, err := txn.Delete(id)
		unlock()
		if err != nil {
			fmt.Fprintln(stderr, err.Error())
			return 1
		}
		if !found {
			fmt.Fprintln(stderr, mcpservers.ErrNotFound.Error())
			return 1
		}
		logger.Log("mcp_server_deleted", audit.Fields{Reason: "id=" + id})
		return printJSON(stdout, stderr, map[string]string{"deleted": id})
	case rest[0] == "sync" && len(rest) <= 2:
		var only string
		if len(rest) == 2 {
			only = rest[1]
			if !mcpservers.ValidID(only) {
				fmt.Fprint(stderr, mcpServerUsage)
				return 2
			}
		}
		return syncServers(cfg, lib, only, stdout, stderr, logger)
	}
	fmt.Fprint(stderr, mcpServerUsage)
	return 2
}

// errForgetRules is a failure to forget a server's tool rules; forgetRules has said why on stderr.
var errForgetRules = errors.New("cannot forget the server's tool rules")

// openStore opens the gateway's database in the state folder.
func openStore(cfg *config.Config) (*store.Store, error) {
	return store.Open(filepath.Join(cfg.StateDir, "gateway.db"))
}

// forgetRules removes a server's catalogue and rules (store.ForgetServer). It reports failure on
// stderr, without any value.
func forgetRules(cfg *config.Config, id string, stderr io.Writer) bool {
	st, err := openStore(cfg)
	if err != nil {
		fmt.Fprintln(stderr, "cannot open the gateway database; the server's tool rules were not forgotten")
		return false
	}
	defer st.Close()
	if err := st.ForgetServer(context.Background(), id); err != nil {
		fmt.Fprintln(stderr, "cannot forget the server's tool rules")
		return false
	}
	return true
}

// upstreamOptions are the sandbox settings for the MCP servers, from the gateway config.
func upstreamOptions(cfg *config.Config) upstream.Options {
	deny := append([]string{}, cfg.Roots...)
	if cfg.Productivity != nil {
		deny = append(deny, cfg.Productivity.Workspace)
	}
	sb := cfg.SandboxRunner()
	return upstream.Options{StateDir: cfg.StateDir, Srt: sb.SRT, AllowRead: sb.AllowRead, DenyRoots: deny}
}

// syncServers connects to each server (or the one named), lists its tools and records them in the
// catalogue. A new tool is Off until it is reviewed. Output holds names, counts and the sandbox
// mode; never a header, argument, environment value or URL.
func syncServers(cfg *config.Config, lib *mcpservers.Library, only string, stdout, stderr io.Writer, logger *audit.Logger) int {
	entries, err := lib.Entries()
	if err != nil {
		fmt.Fprintln(stderr, err.Error())
		return 1
	}
	var targets []mcpservers.Entry
	for _, e := range entries {
		if only == "" || e.ID == only {
			targets = append(targets, e)
		}
	}
	if only != "" && len(targets) == 0 {
		fmt.Fprintln(stderr, mcpservers.ErrNotFound.Error())
		return 1
	}
	st, err := openStore(cfg)
	if err != nil {
		fmt.Fprintln(stderr, "cannot open the gateway database")
		return 1
	}
	defer st.Close()
	code := 0
	for _, e := range targets {
		full, _, err := lib.Resolve([]string{e.ID})
		if err != nil || len(full) != 1 {
			fmt.Fprintf(stderr, "%s: cannot read the server\n", e.Name)
			code = 1
			continue
		}
		ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
		inputs, listed, err := server.ListCatalogue(ctx, upstreamOptions(cfg), full[0]) // the same listing the socket uses
		cancel()
		if err != nil {
			fmt.Fprintf(stderr, "%s: %s\n", e.Name, err.Error())
			code = 1
			continue
		}
		added, err := st.UpsertTools(context.Background(), e.ID, inputs, time.Now().UTC().Format(time.RFC3339), "cli")
		if err != nil {
			fmt.Fprintf(stderr, "%s: cannot record the tools\n", e.Name)
			code = 1
			continue
		}
		where := "http"
		if e.Transport == "stdio" {
			where = "sandbox " + e.SandboxMode()
		}
		fmt.Fprintf(stdout, "%q (%s): %d tools listed, %d new (Off until reviewed)\n", e.Name, where, listed, added)
		for _, t := range inputs {
			fmt.Fprintf(stdout, "  tool %q\n", t.Name)
		}
		logger.Log("mcp_server_synced", audit.Fields{Reason: fmt.Sprintf("id=%s tools=%d new=%d", e.ID, listed, added)})
	}
	return code
}

func printJSON(stdout, stderr io.Writer, v any) int {
	out, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		fmt.Fprintln(stderr, "cannot print the result")
		return 1
	}
	fmt.Fprintln(stdout, string(out))
	return 0
}
