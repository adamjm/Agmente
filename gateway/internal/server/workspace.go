package server

// The productivity workspace (productivity-area-plan 4.5, D-138, D-142, FR-52, FR-59). One project of
// kind productivity is made at start from the config block. Its agents may use only the two omp
// runners, and only under srt. No shortcut reaches it: auto-approve, connector grants, intent tokens
// and phone MCP entries are refused here. Every refusal is audited with a fixed reason, never content.

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"time"

	"acpcode/gateway/internal/audit"
	"acpcode/gateway/internal/config"
	"acpcode/gateway/internal/harness"
	"acpcode/gateway/internal/jsonv"
	"acpcode/gateway/internal/store"
)

// errWorkspaceConfig is the refusal at start when the stored workspace no longer matches the config.
var errWorkspaceConfig = errors.New("the productivity workspace does not match the config: productivity.workspace must name the folder it was created with")

// errWorkspaceRunner and errWorkspaceOverlapStored are refusals at start too: a changed runner could
// make the shell runner the workspace's default, and a code project over the workspace folder would
// work there with none of the workspace's rules.
var (
	errWorkspaceRunner        = errors.New("the productivity workspace does not match the config: productivity.runner must be the runner it was created with")
	errWorkspaceOverlapStored = errors.New("a registered project overlaps the productivity workspace: choose a workspace folder outside every project")
)

// workspaceReason is the data.reason of a method refused in the workspace (plan 5.1).
const workspaceReason = "productivity"

// workspaceWrites are the extension methods refused for the workspace, with the parameter that names
// their project or session: they write into its folder or home, send its content out, or give its
// sessions MCP servers. sessions/setAutoApprove refuses to turn it on there itself (autoapprove.go). The other
// methods that name a project only read, or only tighten the gateway's own lists.
var workspaceWrites = map[string]string{
	"_acpcode/mcp/servers/setEnabled": "sessionId",
	"_acpcode/skills/put":             "projectId",
	"_acpcode/skills/delete":          "projectId",
	"_acpcode/files/upload":           "projectId",
	"_acpcode/git/push":               "projectId",
}

func refusedInWorkspace(message string) *rpcError {
	return &rpcError{Code: rpcRefused, Message: message, Data: map[string]string{"reason": workspaceReason}}
}

// workspaceExtensionRefusal refuses a writing extension method that names the workspace or one of its
// sessions. An unknown project or session is left to the method's own refusal.
func (s *Server) workspaceExtensionRefusal(ctx context.Context, who audit.Who, method string, params *jsonv.Value) *rpcError {
	key, listed := workspaceWrites[method]
	if !listed {
		return nil
	}
	id, ok := params.Get(key).StringValue()
	if !ok || id == "" {
		return nil
	}
	if key == "sessionId" {
		pid, err := s.store.SessionProject(ctx, id)
		if err != nil {
			return &rpcError{Code: rpcInternal, Message: "cannot read sessions"}
		}
		id = pid
	}
	ws, err := s.projectIsWorkspace(ctx, id)
	if err != nil {
		return &rpcError{Code: rpcInternal, Message: "cannot read projects"}
	}
	if !ws {
		return nil
	}
	s.audit.Log("workspace_refused", with(who, audit.Fields{Method: method, Project: id, Reason: "write"}))
	return refusedInWorkspace(method + " is not allowed in the productivity workspace")
}

// workspaceReasonOff is the data.reason of a refusal because the block is not configured.
const workspaceReasonOff = "workspace_off"

// ensureWorkspace runs at Listen. With the block, it creates the workspace project once, inside the
// configured folder, and refuses to start when the stored workspace names another folder. Without the
// block it changes nothing; a stored workspace then starts no agent (workspaceStartRefusal).
func (s *Server) ensureWorkspace(ctx context.Context) error {
	pc := s.cfg.Productivity
	stored, err := s.store.WorkspaceProject(ctx)
	if err != nil {
		return fmt.Errorf("cannot read the productivity workspace: %w", err)
	}
	if pc == nil {
		return nil
	}
	// Projects registered before the workspace (or while the block named no folder) are checked at
	// every start.
	ps, err := s.store.Projects(ctx)
	if err != nil {
		return fmt.Errorf("cannot read projects: %w", err)
	}
	for _, p := range ps {
		if p.Kind != store.KindProductivity && overlaps(p.Path, pc.Workspace) {
			return errWorkspaceOverlapStored
		}
	}
	if stored != nil {
		if stored.Path != pc.Workspace {
			return errWorkspaceConfig
		}
		if stored.Runner != pc.Runner {
			return errWorkspaceRunner
		}
		return nil
	}
	id, err := newProjectID(s.rand)
	if err != nil {
		return fmt.Errorf("cannot create the workspace id: %w", err)
	}
	home := s.projectHome(id)
	if err := prepareHome(home, pc.Workspace, s.rand); err != nil {
		_ = os.RemoveAll(home)
		return fmt.Errorf("cannot create the workspace home: %w", err)
	}
	p := store.Project{
		ID: id, Name: "Productivity", Path: pc.Workspace, Runner: pc.Runner, Kind: store.KindProductivity,
		Created: time.Now().UTC().Format("2006-01-02T15:04:05.000Z"),
	}
	if err := s.store.CreateProject(ctx, p); err != nil {
		_ = os.RemoveAll(home)
		return fmt.Errorf("cannot save the workspace: %w", err)
	}
	s.audit.Log("workspace_created", audit.Fields{Project: id})
	return nil
}

// projectIsWorkspace reports whether the project is the productivity workspace. A read error is
// returned, so the caller can refuse rather than guess.
func (s *Server) projectIsWorkspace(ctx context.Context, projectID string) (bool, error) {
	p, err := s.store.ProjectByID(ctx, projectID)
	if err != nil {
		return false, err
	}
	return p != nil && p.Kind == store.KindProductivity, nil
}

// localAccess reports whether a runner may reach localhost: its own allowLocalBinding, or the
// version 2 ports-only setting of its agent (D-175). A forgotten bool therefore fails closed.
func localAccess(cfg *config.Config, runner string) bool {
	a, ok := cfg.Agent(runner)
	return cfg.RunnerOf(runner).AllowLocalBinding || (ok && a.PortsOnly)
}

// workspaceRunnerAllowed reports whether a runner may run in the workspace: the configured omp
// runners and the productivity.runners list (D-164), each under srt with local binding. The block
// must be on (D-138). Whether its harness is proved is checked separately (harness_gate.go).
func (s *Server) workspaceRunnerAllowed(runner string) bool {
	pc := s.cfg.Productivity
	if pc == nil || runner == "" || s.cfg.RunnerOf(runner).Kind != "srt" || !localAccess(s.cfg, runner) {
		return false
	}
	return runner == pc.Runner || runner == pc.ShellRunner || slices.Contains(pc.Runners, runner)
}

// workspaceStartRefusal is the refusal for starting an agent of a workspace project with a runner. It
// is nil for a project that is not the workspace, and for a workspace runner that is allowed.
func (s *Server) workspaceStartRefusal(ctx context.Context, projectID, runner string) *rpcError {
	ws, err := s.projectIsWorkspace(ctx, projectID)
	if err != nil {
		return &rpcError{Code: rpcInternal, Message: "cannot read projects"}
	}
	if !ws {
		return nil
	}
	if s.cfg.Productivity == nil {
		s.audit.Log("workspace_refused", audit.Fields{Project: projectID, Reason: workspaceReasonOff})
		return &rpcError{Code: rpcRefused, Message: "the productivity workspace is not configured", Data: map[string]string{"reason": workspaceReasonOff}}
	}
	if !s.workspaceRunnerAllowed(runner) {
		s.audit.Log("workspace_refused", audit.Fields{Project: projectID, Reason: "runner"})
		return invalidParams("the productivity workspace runs only its configured runners")
	}
	harness.Refresh() // a start never trusts a cached look at the harness package
	return s.workspaceHarnessRefusal(ctx, projectID, runner)
}

// workspaceGate refuses a request for the workspace before it reaches an agent, the phone's own rules
// of the workspace (D-142, FR-59). It runs after routing, so a is the agent the request would use. It
// returns nil for every other project.
func (s *Server) workspaceGate(ctx context.Context, who audit.Who, a *projectAgent, method string, params *jsonv.Value) *rpcError {
	ws, err := s.projectIsWorkspace(ctx, a.id)
	if err != nil {
		return &rpcError{Code: rpcInternal, Message: "cannot read projects"}
	}
	if !ws {
		return nil
	}
	refuse := func(reason string, rerr *rpcError) *rpcError {
		s.audit.Log("workspace_refused", with(who, audit.Fields{Method: method, Project: a.id, Reason: reason}))
		return rerr
	}
	// Intent and connector tokens never reach the workspace (D-142, FR-59).
	if who.Scope != config.ScopeFull {
		return refuse("scope", forbidden(method))
	}
	if !s.workspaceRunnerAllowed(a.runnerName()) {
		return refuse("runner", invalidParams("the productivity workspace runs only its configured runners"))
	}
	// Claude Code takes its options with each session request, so only the methods the gateway sets
	// them on, or that need none, reach it (FR-103).
	if s.harnessOfRunner(a.runnerName()) == harness.Claude && !workspaceMethods[method] {
		return refuse("method", forbidden(method))
	}
	if rerr := s.workspaceHarnessRefusal(ctx, a.id, a.runnerName()); rerr != nil {
		return refuse(reasonHarnessNotProved, rerr)
	}
	// Phone MCP entries are refused until the gateway proxy is the only server (FR-53). An empty list
	// is no entry, so it passes.
	if list := params.Get("mcpServers"); !list.IsNull() && !(list.Kind == jsonv.Array && len(list.Arr) == 0) {
		rerr := invalidParams("the productivity workspace takes no phone MCP servers")
		rerr.Data = map[string]string{"reason": "phone_servers"}
		return refuse("mcp", rerr)
	}
	// Acting without asking cannot be on in the workspace, at creation either (D-142). An app sends
	// false for every session it makes, so only true is refused (D-179).
	if v := metaAutoApprove(params); v != nil && v.Kind == jsonv.Bool && v.B {
		return refuse("auto_approve", forbidden(method))
	}
	stripHarnessParams(params) // the phone's _meta never configures the harness
	return nil
}

// workspaceOverlap reports whether a folder is, or lies inside, the workspace, or contains it. A
// project may not overlap the workspace: the agent there can write everything inside it (D-138).
func (s *Server) workspaceOverlap(ctx context.Context, real string) (bool, error) {
	ws, err := s.store.WorkspaceProject(ctx)
	if err != nil {
		return false, err
	}
	if ws == nil {
		return false, nil
	}
	return overlaps(real, ws.Path), nil
}

// overlaps reports whether one folder is, or lies inside, the other.
func overlaps(a, b string) bool { return folderHolds(a, b) || folderHolds(b, a) }

// folderHolds reports whether path is dir or lies inside it. It compares the files themselves too,
// because a Mac's file system ignores case and a text comparison does not. path need not exist: its
// existing ancestors are compared.
func folderHolds(dir, path string) bool {
	if config.Within(path, dir) {
		return true
	}
	want, err := os.Stat(dir)
	if err != nil {
		return false
	}
	for {
		if got, err := os.Stat(path); err == nil && os.SameFile(want, got) {
			return true
		}
		up := filepath.Dir(path)
		if up == path {
			return false
		}
		path = up
	}
}

// refuseWorkspaceOverlap returns the -32602 refusal for a project folder that overlaps the workspace,
// and audits it with the reason only.
func (s *Server) refuseWorkspaceOverlap(ctx context.Context, who audit.Who, real string) *rpcError {
	overlap, err := s.workspaceOverlap(ctx, real)
	if err != nil {
		return &rpcError{Code: rpcInternal, Message: "cannot read projects"}
	}
	if !overlap {
		return nil
	}
	s.audit.Log("workspace_refused", with(who, audit.Fields{Reason: "overlap"}))
	return invalidParams("the folder overlaps the productivity workspace: choose a folder outside it")
}

// workspaceID returns the id of the workspace project, or "" when there is none.
func (s *Server) workspaceID(ctx context.Context) (string, error) {
	ws, err := s.store.WorkspaceProject(ctx)
	if err != nil || ws == nil {
		return "", err
	}
	return ws.ID, nil
}

// runnerName is the runner this agent runs: its own, or, before the project's agent starts, the
// project's runner. It takes a.mu briefly and must not be called with it held.
func (a *projectAgent) runnerName() string {
	a.mu.Lock()
	r := a.runner
	a.mu.Unlock()
	if r == "" {
		r = a.s.ownRunner(a.id)
	}
	return r
}
