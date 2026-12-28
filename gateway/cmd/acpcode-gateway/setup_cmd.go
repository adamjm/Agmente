package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"

	"acpcode/gateway/internal/setup"
)

// parse reads a command's flags and the number of words it takes after them. When they are wrong it
// says why, then prints the usage line; -h prints the flags too. ok false means the command ends with
// code. A word too many is not repeated, because it may be a key that was pasted.
func parse(fs *flag.FlagSet, args []string, words int, usage string, stdout, stderr io.Writer) (code int, ok bool) {
	fs.SetOutput(io.Discard)
	err := fs.Parse(args)
	switch {
	case errors.Is(err, flag.ErrHelp):
		fmt.Fprintln(stdout, usage)
		fs.SetOutput(stdout)
		fs.PrintDefaults()
		return 0, false
	case err != nil:
		fmt.Fprintln(stderr, err)
	case fs.NArg() > words:
		fmt.Fprintln(stderr, "There is a word too many. A value goes with its flag.")
	case fs.NArg() < words: // only `devices remove` takes a word
		fmt.Fprintln(stderr, noPhoneID)
	default:
		return 0, true
	}
	fmt.Fprintln(stderr, usage)
	return 2, false
}

// noPhoneID is what `devices remove` says when no id is given.
const noPhoneID = "The id of the phone is missing. Run acpcode-gateway devices to see the ids."

// setupCommand is `acpcode-gateway setup` (simplify-build-plan 2.4): a new config for a new machine,
// or the conversion of an old one. Every answer can be given as a flag, for scripts.
func setupCommand(cfg string, args []string) int {
	fs := flag.NewFlagSet("setup", flag.ContinueOnError)
	var opts setup.Options
	var agents string
	fs.StringVar(&opts.Config, "config", cfg, "the config file (default ~/.acpcode/config.json)")
	fs.StringVar(&opts.Projects, "projects", "", "the folder that holds your projects")
	fs.StringVar(&agents, "agents", "", "the agents to use, separated by commas: bob,claude,assistant")
	fs.StringVar(&opts.ClaudeSecrets, "claude-secrets", "", "the file that holds Claude's settings (its path, never the token)")
	fs.StringVar(&opts.BobSecrets, "bob-secrets", "", "the file that holds BOB_API_KEY (its path, never the key)")
	fs.StringVar(&opts.KeyFile, "assistant-secrets", "", "the file that holds the model key (its path, never the key)")
	fs.StringVar(&opts.ModelURL, "model-url", "", "the assistant's model server, such as http://localhost:8000/v1")
	fs.StringVar(&opts.Model, "model", "", "the model the assistant uses, when the server lists more than one")
	fs.StringVar(&opts.ModelKeyEnv, "model-key-env", "", "the name of the variable that holds the model key (never the key)")
	fs.StringVar(&opts.Address, "address", "", "the address phones use, such as gateway.example.com:8443")
	fs.StringVar(&opts.LoginItem, "login-item", "", "start the gateway at login: yes or no")
	fs.BoolVar(&opts.DryRun, "dry-run", false, "show what would be written and write nothing")
	fs.BoolVar(&opts.Yes, "yes", false, "write without the final question")
	if code, ok := parse(fs, args, 0, "Usage: acpcode-gateway setup [--config <file>] [flags]. It asks for what no flag gives.", os.Stdout, os.Stderr); !ok {
		return code
	}
	if agents != "" {
		opts.Agents = nil
		for _, a := range strings.Split(agents, ",") {
			if a = strings.TrimSpace(a); a != "" {
				opts.Agents = append(opts.Agents, a)
			}
		}
	}
	return setup.Run(setup.DefaultEnv(), opts, os.Stdin, os.Stdout, os.Stderr)
}

// doctorCommand is `acpcode-gateway doctor`: one line per check, exit 0 when all are ok.
func doctorCommand(cfg string, args []string) int {
	fs := flag.NewFlagSet("doctor", flag.ContinueOnError)
	configPath := fs.String("config", cfg, "the config file (default ~/.acpcode/config.json)")
	if code, ok := parse(fs, args, 0, "Usage: acpcode-gateway doctor [--config <file>]", os.Stdout, os.Stderr); !ok {
		return code
	}
	return setup.Doctor(setup.DefaultEnv(), *configPath, os.Stdout)
}

// devicesCommand is `acpcode-gateway devices` (list) and `devices remove <id> [--yes]`.
func devicesCommand(cfg string, args []string) int {
	const usage = "Usage: acpcode-gateway devices [list] | devices remove <id> [--yes] [--config <file>]"
	home := os.Getenv("HOME")
	verb := "list"
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		verb, args = args[0], args[1:]
	}
	fs := flag.NewFlagSet("devices", flag.ContinueOnError)
	configPath := fs.String("config", cfg, "the config file (default ~/.acpcode/config.json)")
	var yes *bool
	id, words := "", 0
	switch verb {
	case "list":
	case "remove":
		yes = fs.Bool("yes", false, "remove without the question")
		// The id may come before or after the flags.
		if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
			id, args = args[0], args[1:]
		} else {
			words = 1
		}
	default:
		fmt.Fprintln(os.Stderr, "devices takes only list or remove.")
		fmt.Fprintln(os.Stderr, usage)
		return 2
	}
	// With the id already taken from the front, or with list, no word is left.
	if code, ok := parse(fs, args, words, usage, os.Stdout, os.Stderr); !ok {
		return code
	}
	if verb == "list" {
		return setup.DevicesList(*configPath, home, os.Stdout, os.Stderr)
	}
	if words == 1 {
		id = fs.Arg(0)
	}
	if id == "" {
		fmt.Fprintln(os.Stderr, noPhoneID)
		fmt.Fprintln(os.Stderr, usage)
		return 2
	}
	return setup.DevicesRemove(*configPath, home, id, *yes, os.Stdin, os.Stdout, os.Stderr)
}
