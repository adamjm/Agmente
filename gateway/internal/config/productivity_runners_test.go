package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// claudeRunner adds a Claude Code runner, its command an absolute path outside the roots and state.
func claudeRunner(t *testing.T, f prodFixture, m map[string]any) map[string]any {
	t.Helper()
	dir := t.TempDir()
	bin := filepath.Join(dir, "claude-agent-acp")
	if err := os.WriteFile(bin, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	runners := m["runners"].(map[string]any)
	runners["box"] = map[string]any{"name": "Claude", "command": []any{bin}, "envPassthrough": []any{"PATH"}}
	return m
}

func TestProductivityRunnersAcceptsOmpAndClaude(t *testing.T) {
	f := newProdFixture(t)
	m := claudeRunner(t, f, f.base())
	p := f.prod()
	p["runners"] = []any{"assistant", "box"}
	m["productivity"] = p
	cfg, err := load(t, m)
	if err != nil {
		t.Fatalf("valid runners refused: %v", err)
	}
	if got := cfg.Productivity.Runners; len(got) != 2 || got[0] != "assistant" || got[1] != "box" {
		t.Fatalf("Runners = %v", got)
	}
}

func TestProductivityRunnersRefusesBobAndUnknownHarnesses(t *testing.T) {
	cases := map[string]struct {
		id   string
		want string
	}{
		"bob":     {"bob", `harness "bob" is not supported`},
		"unknown": {"nope", `names runner "nope", which the config does not list`},
	}
	for name, c := range cases {
		f := newProdFixture(t)
		m := f.base()
		p := f.prod()
		p["runners"] = []any{c.id}
		m["productivity"] = p
		_, err := load(t, m)
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: err = %v, want %q", name, err, c.want)
		}
	}
}

func TestProductivityRunnersNeedSandboxAndLocalBinding(t *testing.T) {
	f := newProdFixture(t)
	m := claudeRunner(t, f, f.base())
	m["runner"] = map[string]any{"kind": "srt", "srt": "/opt/homebrew/bin/srt", "allowedDomains": []any{"api.example.com"}}
	p := f.prod()
	p["runners"] = []any{"box"}
	m["productivity"] = p
	if _, err := load(t, m); err == nil || !strings.Contains(err.Error(), "allowLocalBinding") {
		t.Fatalf("err = %v, want the local binding refusal", err)
	}
}

func TestProductivityRunnersCommandMustLieOutsideRoots(t *testing.T) {
	f := newProdFixture(t)
	m := f.base()
	inside := filepath.Join(f.root, "claude-agent-acp")
	os.WriteFile(inside, []byte("#!/bin/sh\n"), 0o755)
	m["runners"].(map[string]any)["box"] = map[string]any{"command": []any{inside}, "envPassthrough": []any{"PATH"}}
	p := f.prod()
	p["runners"] = []any{"box"}
	m["productivity"] = p
	if _, err := load(t, m); err == nil || !strings.Contains(err.Error(), "outside the project roots") {
		t.Fatalf("err = %v, want the roots refusal", err)
	}
}
