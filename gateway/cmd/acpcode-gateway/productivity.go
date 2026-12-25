package main

import (
	"bufio"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"

	"acpcode/gateway/internal/prodsetup"
)

// stringList is a repeatable flag.
type stringList []string

func (s *stringList) String() string     { return strings.Join(*s, ",") }
func (s *stringList) Set(v string) error { *s = append(*s, v); return nil }

// productivityCommand is `acpcode-gateway --config <file> productivity setup|status [flags]` (D-172).
// It runs on the gateway machine only; no socket method reaches it.
func productivityCommand(configPath string, args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	return runProductivity(prodsetup.DefaultEnv(), configPath, args, stdin, stdout, stderr, canAsk(os.Stdin))
}

// canAsk reports whether a person can answer on f. /dev/null is a character device too, so it is
// ruled out: a run under launchd must be told to use --yes.
func canAsk(f *os.File) bool {
	if !isTerminal(f) {
		return false
	}
	in, err := f.Stat()
	null, nerr := os.Stat(os.DevNull)
	return err == nil && (nerr != nil || !os.SameFile(in, null))
}

// runProductivity is productivityCommand with the machine injected. interactive says whether a person
// can answer a question; when it is false, --yes is needed to change anything.
func runProductivity(env prodsetup.Env, configPath string, args []string, stdin io.Reader, stdout, stderr io.Writer, interactive bool) int {
	if len(args) == 0 || args[0] == "-h" || args[0] == "--help" || args[0] == "help" {
		fmt.Fprint(stdout, productivityHelp())
		return 0
	}
	sub := args[0]
	if sub != "setup" && sub != "status" {
		fmt.Fprintf(stderr, "productivity: %q is not a command: use setup or status\n%s", sub, productivityUsage)
		return 2
	}
	fs := flag.NewFlagSet("productivity "+sub, flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	var opts prodsetup.Options
	var allowRead stringList
	fs.StringVar(&opts.ModelURL, "model-url", "", "the model server's address, http or https, normally ending in /v1")
	fs.StringVar(&opts.Model, "model", "", "the model id to use")
	fs.StringVar(&opts.ModelKeyEnv, "model-key-env", "", "the environment variable that holds the model key (its name only)")
	fs.StringVar(&opts.SecretsFile, "secrets-file", "", "a NAME=value file the workspace runner reads at start")
	fs.BoolVar(&opts.NoModel, "no-model", false, "skip the model server")
	fs.StringVar(&opts.Workspace, "workspace", "", "the workspace folder, inside a project root (default <first root>/productivity)")
	fs.StringVar(&opts.OMP, "omp", "", "the omp program (default: the one already named, else PATH)")
	fs.StringVar(&opts.SRT, "srt", "", "the srt program (default: the one already named, else PATH)")
	fs.Var(&allowRead, "allow-read", "a folder the sandbox may read, repeatable (default: none beyond what omp needs)")
	fs.StringVar(&opts.Timezone, "timezone", "", "the IANA time zone (default: the one /etc/localtime links to)")
	fs.StringVar(&opts.WorkingHours, "working-hours", "", "working hours, HH:MM-HH:MM (default 09:00-17:00)")
	fs.StringVar(&opts.EarlyBefore, "early-before", "", "the early time, HH:MM (default 08:00)")
	fs.IntVar(&opts.ProxyPort, "proxy-port", 0, "the workspace proxy's loopback port (default: the first free of 8790 to 8799)")
	fs.BoolVar(&opts.DryRun, "dry-run", false, "show the change and write nothing (default false)")
	fs.BoolVar(&opts.Yes, "yes", false, "do not ask; needed when input is not a terminal (default false)")
	if sub == "status" {
		fs = flag.NewFlagSet("productivity status", flag.ContinueOnError)
		fs.SetOutput(io.Discard)
	}
	for _, a := range args[1:] {
		if a == "-h" || a == "--help" {
			fmt.Fprint(stdout, productivityHelpFor(sub, fs))
			return 0
		}
	}
	if err := fs.Parse(args[1:]); err != nil {
		fmt.Fprintf(stderr, "productivity %s: %v\nSee productivity %s --help for the flags.\n", sub, err, sub)
		return 2
	}
	if fs.NArg() > 0 {
		fmt.Fprintf(stderr, "productivity %s: an argument belongs to no flag. It is not shown, in case it is a key: a key is never given here, only the name of its variable\n", sub)
		return 2
	}
	opts.AllowRead = allowRead
	if interactive && !opts.Yes && sub == "setup" {
		reader := bufio.NewReader(stdin)
		opts.Confirm = func(question string) bool {
			fmt.Fprint(stdout, question)
			answer, _ := reader.ReadString('\n') // end of input is no
			answer = strings.ToLower(strings.TrimSpace(answer))
			return answer == "y" || answer == "yes"
		}
	}
	return prodsetup.Run(env, configPath, sub, opts, stdout, stderr)
}

// productivityHelp is the help of the whole command: each subcommand and its flags.
func productivityHelp() string {
	setupFS := flag.NewFlagSet("productivity setup", flag.ContinueOnError)
	setupFS.SetOutput(io.Discard)
	var o prodsetup.Options
	var list stringList
	setupFS.StringVar(&o.ModelURL, "model-url", "", "")
	setupFS.StringVar(&o.Model, "model", "", "")
	setupFS.StringVar(&o.ModelKeyEnv, "model-key-env", "", "")
	setupFS.StringVar(&o.SecretsFile, "secrets-file", "", "")
	setupFS.BoolVar(&o.NoModel, "no-model", false, "")
	setupFS.StringVar(&o.Workspace, "workspace", "", "")
	setupFS.StringVar(&o.OMP, "omp", "", "")
	setupFS.StringVar(&o.SRT, "srt", "", "")
	setupFS.Var(&list, "allow-read", "")
	setupFS.StringVar(&o.Timezone, "timezone", "", "")
	setupFS.StringVar(&o.WorkingHours, "working-hours", "", "")
	setupFS.StringVar(&o.EarlyBefore, "early-before", "", "")
	setupFS.IntVar(&o.ProxyPort, "proxy-port", 0, "")
	setupFS.BoolVar(&o.DryRun, "dry-run", false, "")
	setupFS.BoolVar(&o.Yes, "yes", false, "")
	return "Usage: acpcode-gateway --config <file> productivity setup|status [flags]\n" +
		"  setup    turn the productivity workspace on (run on the gateway machine)\n" +
		"  status   show what is still to do\n\n" + productivityHelpFor("setup", setupFS)
}

// productivityHelpFor lists every flag of a subcommand, one line each, with its default.
func productivityHelpFor(sub string, fs *flag.FlagSet) string {
	var b strings.Builder
	if sub == "status" {
		return "Usage: acpcode-gateway --config <file> productivity status\n  status takes no flags; it shows what is still to do and exits 0 when nothing is.\n"
	}
	b.WriteString("Usage: acpcode-gateway --config <file> productivity setup [flags]\n")
	fs.VisitAll(func(f *flag.Flag) {
		def := f.DefValue
		if def == "" {
			def = `""`
		}
		fmt.Fprintf(&b, "  --%s  %s (default %s)\n", f.Name, f.Usage, def)
	})
	return b.String()
}

const productivityUsage = "Usage: acpcode-gateway --config <file> productivity setup|status [flags]; run productivity setup --help for the flags\n"
