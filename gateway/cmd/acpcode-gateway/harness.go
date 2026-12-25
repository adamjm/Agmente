package main

import (
	"context"
	"fmt"
	"io"

	"acpcode/gateway/internal/config"
	"acpcode/gateway/internal/server"
)

const harnessUsage = `usage: acpcode-gateway --config <file> harness probe <runner>
       acpcode-gateway --config <file> harness list <runner>

probe starts the runner's Claude Code harness under its srt sandbox in a throwaway workspace and
records each cell of the contract (FR-103). It uses a made-up token, never the runner's secrets.
list shows the recorded probes of a runner and whether the newest still stands for the binary.
`

// harnessCommand runs the harness subcommands. args is the config flag followed by the subcommand.
func harnessCommand(args []string, stdout, stderr io.Writer) int {
	if len(args) != 4 || args[0] != "--config" {
		fmt.Fprint(stderr, harnessUsage)
		return 2
	}
	cfg, err := config.Load(args[1])
	if err != nil {
		fmt.Fprintln(stderr, err.Error())
		return 1
	}
	st, err := openStore(cfg)
	if err != nil {
		fmt.Fprintln(stderr, "cannot open the gateway database")
		return 1
	}
	defer st.Close()
	ctx := context.Background()
	var out string
	switch args[2] {
	case "probe":
		out, err = server.HarnessProbeCLI(ctx, cfg, st, stderr, args[3])
	case "list":
		out, err = server.HarnessListCLI(ctx, cfg, st, args[3])
	default:
		fmt.Fprint(stderr, harnessUsage)
		return 2
	}
	if err != nil {
		fmt.Fprintln(stderr, err.Error())
		return 1
	}
	fmt.Fprint(stdout, out)
	return 0
}
