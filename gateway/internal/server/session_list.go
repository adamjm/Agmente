package server

// The ACP session/list method answered from the gateway's own store, so listing sessions never
// starts an agent and never spends an agent slot. The wire shape is the ACP one the phone already
// parses: {sessions: [{sessionId, title, cwd, updatedAt}]}, newest activity first. This is separate
// from _acpcode/sessions/index, which carries the richer gateway row; session/list stays on the
// ACP contract so a phone that only speaks ACP sees the sessions it recorded.

import (
	"context"
	"slices"
	"sort"

	"acpcode/gateway/internal/audit"
	"acpcode/gateway/internal/jsonv"
	"acpcode/gateway/internal/store"
)

// acpSessionListRow is one row of an ACP session/list result. The phone's parser reads sessionId,
// title, cwd and updatedAt (and a few aliases); these are the primary keys it looks for first.
type acpSessionListRow struct {
	SessionID string  `json:"sessionId"`
	Title     *string `json:"title"`
	Cwd       string  `json:"cwd"`
	UpdatedAt string  `json:"updatedAt"`
}

// sessionList answers the ACP method session/list {cwd?, limit?, cursor?} from the gateway's store.
// It starts no agent: the gateway records every session it creates, loads or resumes, so the store is
// the authoritative list. A cwd narrows the result to the sessions of the project that owns it; with
// no cwd every recorded session is returned. Rows come back newest activity first, matching the order
// the phone expects.
func (s *Server) sessionList(ctx context.Context, who audit.Who, params *jsonv.Value) (any, *rpcError) {
	cwd, _ := params.Get("cwd").StringValue()

	projectID := ""
	if cwd != "" {
		p, err := s.projectForCwd(ctx, cwd)
		if err != nil {
			return nil, &rpcError{Code: rpcInternal, Message: "cannot read projects"}
		}
		if p == nil {
			// A cwd the gateway does not know is simply a project with no sessions, not an error.
			return map[string]any{"sessions": []acpSessionListRow{}}, nil
		}
		projectID = p.ID
	}

	rows, err := s.store.SessionIndex(ctx, who.Identity, projectID)
	if err != nil {
		return nil, &rpcError{Code: rpcInternal, Message: "cannot read sessions"}
	}
	rows = slices.DeleteFunc(rows, func(r store.SessionRow) bool { return s.isDraftSession(r.SessionID) }) // routine_draft.go

	// cwd in the result is the project's recorded path, so a phone that lists by one cwd sees the same
	// path it sent. Paths are resolved once per project, not per session.
	paths := make(map[string]string, len(rows))
	for _, r := range rows {
		if _, ok := paths[r.ProjectID]; ok {
			continue
		}
		p, err := s.store.ProjectByID(ctx, r.ProjectID)
		if err != nil || p == nil {
			paths[r.ProjectID] = ""
			continue
		}
		paths[r.ProjectID] = p.Path
	}

	out := make([]acpSessionListRow, 0, len(rows))
	for _, r := range rows {
		title := r.Title
		out = append(out, acpSessionListRow{
			SessionID: r.SessionID,
			Title:     title,
			Cwd:       paths[r.ProjectID],
			UpdatedAt: r.LastActivity,
		})
	}

	// Newest activity first, then by id for a stable order within one timestamp, as the store returns.
	sort.Slice(out, func(i, j int) bool {
		if out[i].UpdatedAt != out[j].UpdatedAt {
			return out[i].UpdatedAt > out[j].UpdatedAt
		}
		return out[i].SessionID < out[j].SessionID
	})

	return map[string]any{"sessions": out}, nil
}
