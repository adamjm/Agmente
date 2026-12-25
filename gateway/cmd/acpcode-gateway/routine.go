package main

// `acpcode-gateway --config <file> routine put < routine.json` and `routine list` (plan 10.16, D-143).
// `put` reads one JSON object, the same shape as the phone's routines/save: a new routine has no id
// and stays off until it is rehearsed; an existing one takes its id and currentVersion. Output is the
// saved routine as JSON. Nothing a routine holds is a secret; no value is printed to stderr.

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"

	"acpcode/gateway/internal/audit"
	"acpcode/gateway/internal/config"
	"acpcode/gateway/internal/server"
)

const routineUsage = "Usage: acpcode-gateway --config <file> routine put < routine.json\n" +
	"       acpcode-gateway --config <file> routine list\n"

func routineCommand(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("routine", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	configPath := fs.String("config", "", "config file")
	if err := fs.Parse(args); err != nil || *configPath == "" || fs.NArg() != 1 {
		fmt.Fprint(stderr, routineUsage)
		return 2
	}
	cfg, err := config.Load(*configPath)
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
	switch fs.Arg(0) {
	case "put":
		raw, err := io.ReadAll(io.LimitReader(stdin, 1<<20))
		if err != nil {
			fmt.Fprintln(stderr, "cannot read the routine from stdin")
			return 1
		}
		res, err := server.PutRoutineCLI(ctx, cfg, st, audit.New(stderr), raw)
		if err != nil {
			fmt.Fprintln(stderr, err.Error())
			return 1
		}
		return printRoutineJSON(stdout, stderr, res)
	case "list":
		list, err := server.ListRoutinesCLI(ctx, st)
		if err != nil {
			fmt.Fprintln(stderr, "cannot read routines")
			return 1
		}
		return printRoutineJSON(stdout, stderr, map[string]any{"routines": list})
	}
	fmt.Fprint(stderr, routineUsage)
	return 2
}

func printRoutineJSON(stdout, stderr io.Writer, v any) int {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		fmt.Fprintln(stderr, "cannot print the result")
		return 1
	}
	fmt.Fprintln(stdout, string(b))
	return 0
}
