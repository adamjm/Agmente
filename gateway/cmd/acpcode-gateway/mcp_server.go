package main

// `acpcode-gateway --config <file> mcp-server list|put|delete [id]` (D-107): the Mac admin's way to
// keep the gateway's own MCP server list. `put` reads one JSON entry on stdin. Its secret values
// (header values, stdio arguments and environment values) go to the 0600 secrets file and are never
// printed. Nothing here starts a process, and the gateway reads the files again on each use, so a
// change needs no restart.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"acpcode/gateway/internal/audit"
	"acpcode/gateway/internal/config"
	"acpcode/gateway/internal/mapping"
	"acpcode/gateway/internal/mcpservers"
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
		in, err := readEntry(stdin)
		if err != nil {
			fmt.Fprintln(stderr, "the entry on stdin is not one JSON object, repeats a key, or has a field the list does not have")
			return 1
		}
		// A change to what runs (transport, URL, command, arguments, sandbox, domains) forgets the
		// server's tool rules before the list changes, so a changed server starts all Off (FR-55).
		// Forgetting first is the safe order: if the list write then fails, the rules are only stricter.
		if in.ID != "" {
			if old, _, err := lib.Resolve([]string{in.ID}); err == nil && len(old) == 1 && runChanged(old[0], in) {
				if !forgetRules(cfg, in.ID, stderr) {
					return 1
				}
				// A server leaving the sandbox must not load files it wrote while inside it.
				if old[0].Entry.SandboxMode() == "srt" && in.Sandbox == "none" {
					if err := os.RemoveAll(filepath.Join(cfg.StateDir, "mcp-home", in.ID)); err != nil {
						fmt.Fprintln(stderr, "cannot empty the server's home folder")
						return 1
					}
				}
			}
		}
		entry, err := lib.Put(in)
		if err != nil {
			fmt.Fprintln(stderr, err.Error())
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
		if entries, err := lib.Entries(); err == nil && slices.ContainsFunc(entries, func(e mcpservers.Entry) bool { return e.ID == id }) {
			if !forgetRules(cfg, id, stderr) {
				return 1
			}
		}
		// The server's productivity mapping goes with it, even when the list no longer holds it (D-145).
		if err := mapping.Delete(mapping.Dir(cfg.StateDir), id); err != nil {
			fmt.Fprintln(stderr, "cannot delete the server's mapping")
			return 1
		}
		found, err := lib.Delete(id)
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

// readEntry reads one entry. encoding/json matches keys without case and lets a later one win, so
// a repeated key ("sandbox" and "Sandbox") or a second value is refused: what was written is what
// is stored.
func readEntry(stdin io.Reader) (mcpservers.Input, error) {
	var in mcpservers.Input
	data, err := io.ReadAll(io.LimitReader(stdin, maxEntryBytes+1))
	if err != nil || len(data) > maxEntryBytes || !json.Valid(data) {
		return in, errors.New("not one JSON value")
	}
	if err := uniqueKeys(json.NewDecoder(bytes.NewReader(data))); err != nil {
		return in, err
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	err = dec.Decode(&in)
	return in, err
}

// uniqueKeys walks one valid JSON value and refuses an object with two keys that differ at most by
// case.
func uniqueKeys(dec *json.Decoder) error {
	tok, err := dec.Token()
	if err != nil {
		return err
	}
	open, ok := tok.(json.Delim)
	if !ok {
		return nil
	}
	var seen []string
	for dec.More() {
		if open == '{' {
			key, err := dec.Token()
			if err != nil {
				return err
			}
			name, _ := key.(string)
			if slices.ContainsFunc(seen, func(s string) bool { return strings.EqualFold(s, name) }) {
				return errors.New("a key is repeated")
			}
			seen = append(seen, name)
		}
		if err := uniqueKeys(dec); err != nil {
			return err
		}
	}
	_, err = dec.Token()
	return err
}

// runChanged is true when the new entry would run something else than the stored one: a different
// transport, URL, command, sandbox, allowed domains, arguments or environment (NODE_OPTIONS or a
// server address can change what runs). Headers and
// the display fields do not change what runs, so they keep the rules.
func runChanged(old mcpservers.Full, in mcpservers.Input) bool {
	if old.Entry.Transport != in.Transport || old.Entry.URL != in.URL || old.Entry.Command != in.Command {
		return true
	}
	if old.Entry.SandboxMode() != (mcpservers.Entry{Sandbox: in.Sandbox}).SandboxMode() {
		return true
	}
	if !slices.Equal(old.Entry.AllowedDomains, in.AllowedDomains) {
		return true
	}
	return !slices.Equal(old.Secrets.Args, in.Args) || !slices.Equal(old.Secrets.Env, in.Env)
}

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
	return upstream.Options{StateDir: cfg.StateDir, Srt: cfg.Runner.SRT, AllowRead: cfg.Runner.AllowRead, DenyRoots: deny}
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
		c, err := upstream.Connect(full[0].Entry, full[0].Secrets, upstreamOptions(cfg))
		if err != nil {
			fmt.Fprintf(stderr, "%s: %s\n", e.Name, err.Error())
			code = 1
			continue
		}
		ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
		tools, err := c.ListTools(ctx)
		cancel()
		_ = c.Close()
		if err != nil {
			fmt.Fprintf(stderr, "%s: %s\n", e.Name, err.Error())
			code = 1
			continue
		}
		inputs, err := upstream.ToolInputs(tools)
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
		fmt.Fprintf(stdout, "%q (%s): %d tools listed, %d new (Off until reviewed)\n", e.Name, where, len(tools), added)
		for _, t := range inputs {
			fmt.Fprintf(stdout, "  tool %q\n", t.Name)
		}
		logger.Log("mcp_server_synced", audit.Fields{Reason: fmt.Sprintf("id=%s tools=%d new=%d", e.ID, len(tools), added)})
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
