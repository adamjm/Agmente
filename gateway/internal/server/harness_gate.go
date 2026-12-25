package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"

	"acpcode/gateway/internal/audit"
	"acpcode/gateway/internal/config"
	"acpcode/gateway/internal/harness"
	"acpcode/gateway/internal/jsonv"
	"acpcode/gateway/internal/store"
)

// reasonHarnessNotProved is the refusal reason of a workspace start whose harness has no valid probe
// record (D-164, FR-103). A claude runner needs one; omp keeps its version check and needs none.
const reasonHarnessNotProved = "harness_not_proved"

// commandOf is the command of a configured runner, or nil when the runner is not configured.
func (s *Server) commandOf(runner string) []string {
	for _, a := range s.cfg.Runners {
		if a.ID == runner {
			return a.Command
		}
	}
	return nil
}

// harnessOfRunner names the harness a runner runs, by its command ("" when it is not a known one).
func (s *Server) harnessOfRunner(runner string) string {
	name, err := harness.Detect(s.commandOf(runner))
	if err != nil {
		return ""
	}
	return name
}

// proofReason is "" when the runner's harness may run in the workspace now, and the reason it may
// not otherwise. omp needs no record. A claude runner needs the newest probe of its runner to match
// the binary installed now, with every cell passed (harness.Proved).
func (s *Server) proofReason(ctx context.Context, runner string) string {
	name := s.harnessOfRunner(runner)
	if name != harness.Claude {
		return ""
	}
	rec, err := s.store.LatestHarnessRecord(ctx, runner)
	if err != nil {
		return "the probe records cannot be read"
	}
	ident, _, err := s.harnessIdentity(runner)
	if err != nil {
		return err.Error()
	}
	var hr *harness.Record
	if rec != nil {
		cells := map[string]string{}
		if json.Unmarshal([]byte(rec.Cells), &cells) != nil {
			cells = nil // an unreadable record proves nothing
		}
		hr = &harness.Record{
			Runner: rec.Runner, Harness: rec.Harness, Cells: cells,
			Identity: harness.Identity{
				CommandHash: rec.CommandHash, BinaryPath: rec.BinaryPath, BinarySize: rec.BinarySize,
				BinaryMtime: rec.BinaryMtime, Adapter: rec.AdapterVersion,
			},
		}
	}
	return harness.Proved(hr, runner, name, ident)
}

// claudeExecutableEnv names the Claude Code binary the adapter starts, when it is not its own.
const claudeExecutableEnv = "CLAUDE_CODE_EXECUTABLE"

// harnessIdentity is what a proof of a runner is bound to: its command and, when the runner sets
// CLAUDE_CODE_EXECUTABLE (secrets file or passed environment), that binary too. It returns that path
// for the probe to use; the path is never logged or sent.
func (s *Server) harnessIdentity(runner string) (harness.Identity, string, error) {
	ident, err := harness.Identify(s.commandOf(runner))
	if err != nil {
		return ident, "", err
	}
	a, err := agentFor(s.cfg, store.Project{Runner: runner})
	if err != nil {
		return ident, "", errors.New("the runner is not configured")
	}
	secrets, err := secretEnv(a)
	if err != nil {
		return ident, "", errors.New("the runner's secrets file cannot be read")
	}
	exe := ""
	for _, kv := range append(agentEnv(a.EnvPassthrough, ""), secrets...) { // a later entry wins
		if v, ok := strings.CutPrefix(kv, claudeExecutableEnv+"="); ok {
			exe = v
		}
	}
	if exe != "" {
		if !filepath.IsAbs(exe) || config.Within(exe, s.cfg.StateDir) || isInsideRoots(exe, s.roots) {
			return ident, "", errors.New("the Claude Code executable must lie outside the project roots and the state folder")
		}
		other, err := harness.Identify([]string{exe})
		if err != nil {
			return ident, "", errors.New("the Claude Code executable cannot be read")
		}
		ident.CommandHash = fmt.Sprintf("%s:%s:%d:%d", ident.CommandHash, other.CommandHash, other.BinarySize, other.BinaryMtime)
	}
	return ident, exe, nil
}

// workspaceHarnessRefusal refuses a workspace start whose harness is not proved (-32001,
// harness_not_proved). It is nil for a project that is not the workspace, and for a proved harness.
func (s *Server) workspaceHarnessRefusal(ctx context.Context, projectID, runner string) *rpcError {
	reason := s.proofReason(ctx, runner)
	if reason == "" {
		return nil
	}
	s.audit.Log("workspace_refused", audit.Fields{Project: projectID, Reason: reasonHarnessNotProved})
	return &rpcError{Code: rpcRefused, Message: "the harness is not proved for the productivity workspace: " + reason, Data: map[string]string{"reason": reasonHarnessNotProved}}
}

// workspaceClaude is true when a request for this agent must carry the gateway's Claude Code options:
// the agent's project is the workspace and its runner runs Claude Code (FR-103). The caller holds
// a.mu: the runner is read without taking it (runnerName would take it again).
func (s *Server) workspaceClaude(ctx context.Context, a *projectAgent) bool {
	runner := a.runner
	if runner == "" {
		runner = s.ownRunner(a.id)
	}
	if s.harnessOfRunner(runner) != harness.Claude {
		return false
	}
	ws, err := s.projectIsWorkspace(ctx, a.id)
	return err == nil && ws
}

// runnerReadyInWorkspace is the initialize flag for a runner: it could start in the workspace now.
func (s *Server) runnerReadyInWorkspace(runner string) bool {
	return s.workspaceRunnerAllowed(runner) && s.proofReason(context.Background(), runner) == ""
}

// probeRecord is the probe's result as stored: its cells and the identity it ran under.
func probeRecord(runner string, ident harness.Identity, cells map[string]string) (store.HarnessRecord, error) {
	b, err := json.Marshal(cells)
	if err != nil {
		return store.HarnessRecord{}, err
	}
	return store.HarnessRecord{
		Runner: runner, Harness: harness.Claude, CommandHash: ident.CommandHash, BinaryPath: ident.BinaryPath,
		BinarySize: ident.BinarySize, BinaryMtime: ident.BinaryMtime, AdapterVersion: ident.Adapter, Cells: string(b),
	}, nil
}

// workspaceRunnerKnown is true for a runner the productivity block names for the workspace: the omp
// pair and the productivity.runners list (D-164, D-169). It does not check the harness is proved.
func (s *Server) workspaceRunnerKnown(id string) bool {
	pc := s.cfg.Productivity
	if pc == nil || id == "" {
		return false
	}
	return id == pc.Runner || id == pc.ShellRunner || slices.Contains(pc.Runners, id)
}

// workspaceMethods are the only agent methods a Claude Code agent in the workspace takes. Any other one (session/fork, an
// extension method, authenticate) could make a session, or change the harness, without the gateway's
// options (FR-103).
var workspaceMethods = map[string]bool{
	"session/new": true, "session/load": true, "session/resume": true, "session/prompt": true, "session/cancel": true,
	"session/set_mode": true, "session/set_model": true, "session/set_config_option": true,
	"session/close": true, "session/delete": true,
}

// dropsNotification is true for a notification to a Claude Code agent in the workspace. Only session/cancel is sent as
// one: a session request sent without an id would reach the harness without the gateway's options.
func (s *Server) dropsNotification(ctx context.Context, who audit.Who, a *projectAgent, method string) bool {
	ws, err := s.projectIsWorkspace(ctx, a.id)
	if (err == nil && !ws) || s.harnessOfRunner(a.runnerName()) != harness.Claude {
		return false
	}
	s.audit.Log("dropped", with(who, audit.Fields{Method: method, Project: a.id}))
	return true
}

// stripHarnessParams removes what the phone could use to configure the harness in the workspace:
// every _meta key that is not the gateway's own, and additional directories.
func stripHarnessParams(params *jsonv.Value) {
	dropKey(params, "additionalDirectories")
	meta := params.Get("_meta")
	if meta == nil || meta.Kind != jsonv.Object {
		dropKey(params, "_meta")
		return
	}
	for _, k := range slices.Clone(meta.Keys) {
		if !strings.HasPrefix(k, "acpcode/") {
			dropKey(meta, k)
		}
	}
	if len(meta.Keys) == 0 {
		dropKey(params, "_meta")
	}
}

// dropKey removes one key of a JSON object, keeping the order of the others.
func dropKey(v *jsonv.Value, key string) {
	if v == nil || v.Kind != jsonv.Object {
		return
	}
	delete(v.Obj, key)
	v.Keys = slices.DeleteFunc(v.Keys, func(k string) bool { return k == key })
}
