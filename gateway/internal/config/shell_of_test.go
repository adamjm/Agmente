package config

import (
	"strings"
	"testing"
)

// The productivity shell runner is the same agent as the productivity runner with shell commands on
// (simplify 5, D-179). ShellOf names that agent; it is "" for every other runner.
func TestShellOfNamesTheProductivityRunner(t *testing.T) {
	f := newProdFixture(t)
	m := f.base()
	m["productivity"] = f.prod()
	cfg, err := load(t, m)
	if err != nil {
		t.Fatalf("valid productivity block refused: %v", err)
	}
	if got := cfg.ShellOf("assistant-shell"); got != "assistant" {
		t.Fatalf("ShellOf(assistant-shell) = %q; want assistant", got)
	}
	for _, id := range []string{"assistant", "bob", "", "nope"} {
		if got := cfg.ShellOf(id); got != "" {
			t.Fatalf("ShellOf(%q) = %q; want empty", id, got)
		}
	}
}

func TestShellOfIsEmptyWithoutAProductivityBlock(t *testing.T) {
	cfg, err := load(t, newProdFixture(t).base())
	if err != nil {
		t.Fatal(err)
	}
	if got := cfg.ShellOf("assistant-shell"); got != "" {
		t.Fatalf("ShellOf without the block = %q; want empty", got)
	}
}

// A version 1 file that names the shell runner as defaultRunner started before this rule, so it must
// still start: the productivity runner becomes the default, and the config says so (D-179).
func TestAShellDefaultRunnerIsReplacedNotRefused(t *testing.T) {
	f := newProdFixture(t)
	m := f.base()
	m["productivity"] = f.prod()
	m["defaultRunner"] = "assistant-shell"
	cfg, err := load(t, m)
	if err != nil {
		t.Fatalf("a config that started before must still load: %v", err)
	}
	if cfg.DefaultRunner != "assistant" {
		t.Fatalf("DefaultRunner = %q; want assistant, never the shell runner", cfg.DefaultRunner)
	}
	if !strings.Contains(cfg.ShellDefaultNote, "defaultRunner") || !strings.Contains(cfg.ShellDefaultNote, "assistant-shell") {
		t.Fatalf("ShellDefaultNote = %q; want it to say what was replaced", cfg.ShellDefaultNote)
	}

	m["defaultRunner"] = "bob"
	cfg, err = load(t, m)
	if err != nil || cfg.DefaultRunner != "bob" || cfg.ShellDefaultNote != "" {
		t.Fatalf("another default is untouched: %v, default %q, note %q", err, cfg.DefaultRunner, cfg.ShellDefaultNote)
	}
}
