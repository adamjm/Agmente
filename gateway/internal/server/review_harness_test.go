package server

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"acpcode/gateway/internal/audit"
	"acpcode/gateway/internal/config"
	"acpcode/gateway/internal/jsonv"
)

func gateParams(t *testing.T, raw string) *jsonv.Value {
	t.Helper()
	v, err := jsonv.Parse([]byte(raw))
	if err != nil {
		t.Fatal(err)
	}
	return v
}

// The workspace forwards only the methods it has rules for. session/fork (or any extension method)
// would make a session in the harness with the phone's own options, and a session/new sent as a
// notification would skip the gateway's options.
func TestWorkspaceForwardsOnlyKnownMethodsAndNoPhoneOptions(t *testing.T) {
	e := newWorkspaceEnv(t)
	a := &projectAgent{s: e.s, id: e.id, runner: "assistant"}
	who := audit.Who{Identity: "me", Device: "d", Scope: config.ScopeFull}
	ctx := context.Background()
	e.s.cfg.Runners = append(e.s.cfg.Runners, config.AgentRunner{ID: "cc", Command: []string{"/usr/local/bin/claude-agent-acp"}})
	e.s.cfg.Productivity.Runners = []string{"cc"}
	claude := &projectAgent{s: e.s, id: e.id, runner: "cc"}
	for _, m := range []string{"session/fork", "authenticate", "_vendor/run", "session/set_config"} {
		if rerr := e.s.workspaceGate(ctx, who, claude, m, jsonv.Obj()); rerr == nil || rerr.Code != forbidden(m).Code {
			t.Errorf("%s was not refused as a method: %+v", m, rerr)
		}
	}
	if !e.s.dropsNotification(ctx, who, claude, "session/new") {
		t.Error("session/new as a notification reaches the workspace agent")
	}
	p := gateParams(t, `{"cwd":"/x","additionalDirectories":["/"],"_meta":{"acpcode/mcpEnabled":[],"systemPrompt":"x","additionalRoots":["/"],"claudeCode":{"options":{"tools":["Bash"]}}}}`)
	if rerr := e.s.workspaceGate(ctx, who, a, "session/new", p); rerr != nil {
		t.Fatalf("session/new refused: %+v", rerr)
	}
	want := `{"cwd":"/x","_meta":{"acpcode/mcpEnabled":[]}}`
	if got := string(p.Marshal()); got != want {
		t.Errorf("params for the agent = %s, want %s", got, want)
	}
}

// CLAUDE_CODE_EXECUTABLE is what actually runs, so it is part of the proof, and no agent may be
// able to write it.
func TestTheClaudeExecutableIsPartOfTheProof(t *testing.T) {
	s := probeServer(t, probeWrapper(t, false))
	exe := filepath.Join(t.TempDir(), "claude")
	if err := os.WriteFile(exe, []byte("one"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv(claudeExecutableEnv, exe)
	s.cfg.Runners[0].EnvPassthrough = []string{claudeExecutableEnv}
	before, got, err := s.harnessIdentity("box")
	if err != nil || got != exe {
		t.Fatalf("identity: %q %v", got, err)
	}
	if err := os.WriteFile(exe, []byte("another"), 0o755); err != nil {
		t.Fatal(err)
	}
	if after, _, _ := s.harnessIdentity("box"); before.Same(after) {
		t.Error("a replaced executable kept the proof")
	}
	s.roots = []string{filepath.Dir(exe)}
	if _, _, err := s.harnessIdentity("box"); err == nil {
		t.Error("an executable inside a project root was accepted")
	}
}
