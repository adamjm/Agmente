package server

import (
	"context"
	"fmt"
	"io"
	"strings"

	"acpcode/gateway/internal/config"
	"acpcode/gateway/internal/store"
)

// PrepareRunners makes the stored projects agree with the config, once, when the gateway starts.
// A project with no runner (made before multi-runner) gets the config's default, and keeps it. A
// project whose runner is no longer in the config stops the start with an error that names it:
// the gateway never moves a project to another agent.
func PrepareRunners(ctx context.Context, cfg *config.Config, db *store.Store) error {
	if _, err := db.AssignUnsetRunners(ctx, cfg.DefaultRunner); err != nil {
		return fmt.Errorf("assign runners: %w", err)
	}
	ps, err := db.Projects(ctx)
	if err != nil {
		return fmt.Errorf("read projects: %w", err)
	}
	var missing []string
	for _, p := range ps {
		if _, ok := cfg.Agent(p.Runner); !ok {
			missing = append(missing, fmt.Sprintf("%s (runner %q)", p.ID, p.Runner))
		}
	}
	if len(missing) > 0 {
		return fmt.Errorf("projects use a runner that is not in the config: %s. Add the runner back to runners, or remove the project", strings.Join(missing, ", "))
	}
	return nil
}

// runnerView is the config as one runner sees it: the runner's own block is its Runner, and every
// other setting is shared (D-167). A config with no runner blocks gives the shared block to all.
func runnerView(cfg *config.Config, id string) *config.Config {
	c := *cfg
	c.Runner = cfg.RunnerOf(id)
	return &c
}

// buildRunners makes one runner implementation for each configured runner id (D-167). The default
// runner's comes back apart, as the server's runner field; the others are keyed by id.
func buildRunners(cfg *config.Config, r io.Reader) (runner, map[string]runner) {
	def := newRunner(runnerView(cfg, cfg.DefaultRunner), r)
	others := map[string]runner{}
	for _, a := range cfg.Runners {
		if a.ID == cfg.DefaultRunner {
			continue
		}
		others[a.ID] = newRunner(runnerView(cfg, a.ID), r)
	}
	return def, others
}

// runnerFor is the runner that starts, runs git for and stops the agents of runner id, "" being the
// project's default. Its kind is the runner's own (D-167). An id that is not configured never gets
// here: the start checks it first, so it falls back to the default runner.
func (s *Server) runnerFor(id string) runner {
	if id == "" || id == s.cfg.DefaultRunner {
		return s.runner
	}
	if r, ok := s.runners[id]; ok {
		return r
	}
	return s.runner
}

// execProject is the project as the gateway runs git, snapshots, status and push for it: its Runner
// is the runner whose exec is used. The rule: the project's own runner, unless that one is kind
// "host" while another configured runner is isolated, because an isolated agent can then write
// .git and git on the host would act on it. Then it is the first srt runner in config order, else
// the first runner of another isolated kind in config order. With only host runners nothing changes.
func (s *Server) execProject(p store.Project) store.Project {
	own := p.Runner
	if own == "" {
		own = s.cfg.DefaultRunner
	}
	if s.cfg.RunnerOf(own).Kind != "host" {
		return p
	}
	pick := ""
	for _, a := range s.cfg.Runners {
		switch s.cfg.RunnerOf(a.ID).Kind {
		case "srt":
			p.Runner, p.Secondary = a.ID, true
			return p
		case "podman", "apple":
			if pick == "" {
				pick = a.ID
			}
		}
	}
	if pick != "" {
		p.Runner, p.Secondary = pick, true
	}
	return p
}

// wireRunners gives every srt runner the workspace's start hook (srtRunner.workspace).
func (s *Server) wireRunners() {
	if sr, ok := s.runner.(*srtRunner); ok {
		sr.workspace = s.workspaceAgentFiles // the overlay and the omp version check (D-146)
	}
	for _, r := range s.runners {
		if sr, ok := r.(*srtRunner); ok {
			sr.workspace = s.workspaceAgentFiles
		}
	}
}

// isolationOf names the isolation a runner kind gives its agent, for the app (D-167): "none" on the
// host, "sandbox" under srt, "container" under podman and "vm" under the Apple container runner.
func isolationOf(kind string) string {
	switch kind {
	case "host":
		return "none"
	case "srt":
		return "sandbox"
	case "podman":
		return "container"
	case "apple":
		return "vm"
	}
	return "unknown"
}
