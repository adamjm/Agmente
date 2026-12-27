package main

// `acpcode-gateway --config <file> tool-rule list [server-id]` and `tool-rule set <server-id> <tool>
// --rule runs|asks|off [--class read|change|send] [--reversible yes|no] [--reviewed <schema-hash>]` (FR-55, FR-57, D-140).
// The Mac admin sets each tool's rule here. A new or changed tool asks until a rule other than off
// is set with the schema hash the admin reviewed: the hash shown by `list`. The store does not mark a
// tool reviewed when a rule is set, so this command requires the hash to be given (the store refuses
// any other). Output holds names, classes, rules and hashes; never a secret. A new tool is stored as
// asks, and asks is what a call gets until it is reviewed; off is the owner's own choice (D-178).

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"slices"
	"strings"
	"time"

	"acpcode/gateway/internal/audit"
	"acpcode/gateway/internal/config"
	"acpcode/gateway/internal/mcpservers"
	"acpcode/gateway/internal/store"
)

const toolRuleUsage = "Usage: acpcode-gateway --config <file> tool-rule list [server-id]\n" +
	"       acpcode-gateway --config <file> tool-rule set <server-id> <tool> --rule runs|asks|off [--class read|change|send] [--reversible yes|no] [--reviewed <schema-hash>]\n"

func toolRuleCommand(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("tool-rule", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	configPath := fs.String("config", "", "config file")
	if err := fs.Parse(args); err != nil || *configPath == "" || fs.NArg() == 0 {
		fmt.Fprint(stderr, toolRuleUsage)
		return 2
	}
	rest := fs.Args()
	cfg, err := config.Load(*configPath)
	if err != nil {
		fmt.Fprintln(stderr, err.Error())
		return 1
	}
	lib := mcpservers.Open(cfg.StateDir)
	switch rest[0] {
	case "list":
		if len(rest) > 2 {
			fmt.Fprint(stderr, toolRuleUsage)
			return 2
		}
		only := ""
		if len(rest) == 2 {
			only = rest[1]
		}
		return listRules(cfg, lib, only, stdout, stderr)
	case "set":
		if len(rest) < 3 {
			fmt.Fprint(stderr, toolRuleUsage)
			return 2
		}
		return setRule(cfg, lib, rest[1], rest[2], rest[3:], stdout, stderr)
	}
	fmt.Fprint(stderr, toolRuleUsage)
	return 2
}

// listRules prints each server's sandbox mode and its tools with class, rule and schema hash.
func listRules(cfg *config.Config, lib *mcpservers.Library, only string, stdout, stderr io.Writer) int {
	entries, err := lib.Entries()
	if err != nil {
		fmt.Fprintln(stderr, err.Error())
		return 1
	}
	if only != "" && !slices.ContainsFunc(entries, func(e mcpservers.Entry) bool { return e.ID == only }) {
		fmt.Fprintln(stderr, mcpservers.ErrNotFound.Error())
		return 1
	}
	st, err := openStore(cfg)
	if err != nil {
		fmt.Fprintln(stderr, "cannot open the gateway database")
		return 1
	}
	defer st.Close()
	ctx := context.Background()
	for _, e := range entries {
		if only != "" && e.ID != only {
			continue
		}
		rev, err := st.SourceRevision(ctx, e.ID)
		if err != nil {
			fmt.Fprintln(stderr, "cannot read the tool rules")
			return 1
		}
		tools, err := st.ListTools(ctx, e.ID)
		if err != nil {
			fmt.Fprintln(stderr, "cannot read the tool rules")
			return 1
		}
		fmt.Fprintf(stdout, "%s id=%s sandbox=%s revision=%d\n", fmt.Sprintf("%q", e.Name), e.ID, e.SandboxMode(), rev)
		if len(tools) == 0 {
			fmt.Fprintln(stdout, "  (no tools recorded; run mcp-server sync)")
		}
		for _, t := range tools {
			reviewed := "not reviewed"
			if t.ReviewedHash != "" && t.ReviewedHash == t.SchemaHash {
				reviewed = "reviewed"
			} else if t.ReviewedHash != "" {
				reviewed = "changed since review"
			}
			fmt.Fprintf(stdout, "  %q class=%s rule=%s reversible=%t %s schema=%s\n", t.Name, t.Class, t.Rule, t.Reversible, reviewed, t.SchemaHash)
		}
	}
	return 0
}

// setRule sets one tool's rule. A rule other than off needs --reviewed with the tool's current
// schema hash; the store refuses any other value.
func setRule(cfg *config.Config, lib *mcpservers.Library, serverID, tool string, flags []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("tool-rule set", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	rule := fs.String("rule", "", "runs, asks or off")
	class := fs.String("class", "", "read, change or send (optional)")
	reversible := fs.String("reversible", "", "yes or no: whether the owner can undo a call to this tool (optional; a tool is no until set)")
	reviewed := fs.String("reviewed", "", "the tool's schema hash, as shown by tool-rule list")
	if err := fs.Parse(flags); err != nil || fs.NArg() != 0 {
		fmt.Fprint(stderr, toolRuleUsage)
		return 2
	}
	if !mcpservers.ValidID(serverID) || tool == "" {
		fmt.Fprint(stderr, toolRuleUsage)
		return 2
	}
	switch *rule {
	case store.RuleRuns, store.RuleAsks, store.RuleOff:
	default:
		fmt.Fprintln(stderr, "--rule must be runs, asks or off")
		return 2
	}
	if *rule != store.RuleOff && *reviewed == "" {
		fmt.Fprintln(stderr, "a rule other than off needs --reviewed with the tool's schema hash (see tool-rule list)")
		return 2
	}
	entries, err := lib.Entries()
	if err != nil {
		fmt.Fprintln(stderr, err.Error())
		return 1
	}
	if !slices.ContainsFunc(entries, func(e mcpservers.Entry) bool { return e.ID == serverID }) {
		fmt.Fprintln(stderr, mcpservers.ErrNotFound.Error())
		return 1
	}
	st, err := openStore(cfg)
	if err != nil {
		fmt.Fprintln(stderr, "cannot open the gateway database")
		return 1
	}
	defer st.Close()
	ctx := context.Background()
	rev, err := st.SourceRevision(ctx, serverID)
	if err != nil {
		fmt.Fprintln(stderr, "cannot read the tool rules")
		return 1
	}
	if *rule == store.RuleRuns && *reversible == "no" {
		fmt.Fprintln(stderr, "a tool that cannot be undone cannot be set to runs")
		return 2
	}
	change := store.RuleChange{Name: tool, Rule: *rule, ReviewedHash: strings.TrimSpace(*reviewed), Class: *class}
	switch *reversible {
	case "yes":
		yes := true
		change.Reversible = &yes
	case "no":
		no := false
		change.Reversible = &no
	case "":
	default:
		fmt.Fprintln(stderr, "--reversible must be yes or no")
		return 2
	}
	next, err := st.SetToolRules(ctx, serverID, rev, []store.RuleChange{change}, time.Now().UTC().Format(time.RFC3339), "cli")
	if err != nil {
		fmt.Fprintln(stderr, ruleError(err))
		return 1
	}
	// Names and settings only.
	audit.New(stderr).Log("tool_rule_set", audit.Fields{Reason: fmt.Sprintf("id=%s tool=%q rule=%s class=%q reversible=%q revision=%d", serverID, tool, *rule, *class, *reversible, next)})
	fmt.Fprintf(stdout, "%q rule=%s (revision %d)\n", tool, *rule, next)
	return 0
}

// ruleError names the refusal. The store's texts name a tool, never a value.
func ruleError(err error) string {
	switch {
	case errors.Is(err, store.ErrStaleRevision):
		return "the tool rules changed since they were read; run the command again"
	case errors.Is(err, store.ErrUnknownTool):
		return "no such tool on this server; run mcp-server sync first"
	case errors.Is(err, store.ErrRuleRefused), errors.Is(err, store.ErrNotReviewed):
		return err.Error()
	}
	return "the rule was not set"
}
