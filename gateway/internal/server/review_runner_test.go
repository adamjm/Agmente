package server

import (
	"context"
	"testing"

	"acpcode/gateway/internal/config"
	"acpcode/gateway/internal/store"
)

// execRecorder is a runner that only notes which runner git ran under.
type execRecorder struct {
	runner
	name string
	got  *[]string
}

func (r execRecorder) exec(context.Context, store.Project, string, []string, []string, []byte) (gitResult, error) {
	*r.got = append(*r.got, r.name)
	return gitResult{}, nil
}

// An isolated agent can write .git, so git must not then run on the host for that project.
func TestGitNeverRunsOnTheHostBesideAnIsolatedRunner(t *testing.T) {
	agents := func(kinds ...string) []config.AgentRunner {
		var out []config.AgentRunner
		for i, k := range kinds {
			out = append(out, config.AgentRunner{ID: k + string(rune('a'+i)), Command: []string{"x"}, Runner: config.Runner{Kind: k}})
		}
		return out
	}
	for _, c := range []struct {
		kinds []string
		want  string
	}{
		{[]string{"host", "podman", "srt"}, "srtc"},
		{[]string{"host", "apple"}, "appleb"},
		{[]string{"host", "host"}, "hosta"},
		{[]string{"podman", "host"}, "podmana"},
	} {
		var got []string
		cfg := &config.Config{StateDir: t.TempDir(), Runners: agents(c.kinds...)}
		cfg.DefaultRunner = cfg.Runners[0].ID
		s := &Server{cfg: cfg, runners: map[string]runner{}}
		s.runner = execRecorder{name: cfg.DefaultRunner, got: &got}
		for _, a := range cfg.Runners[1:] {
			s.runners[a.ID] = execRecorder{name: a.ID, got: &got}
		}
		if _, err := s.runGit(context.Background(), store.Project{ID: "p", Runner: cfg.DefaultRunner, Path: "/p"}, nil, nil, "status"); err != nil {
			t.Fatal(err)
		}
		if len(got) != 1 || got[0] != c.want {
			t.Errorf("%v: git ran under %v, want %s", c.kinds, got, c.want)
		}
	}
}
