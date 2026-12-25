package server

// _acpcode/artifacts/list {sessionId | runId} (goals plan 22.1, D-166, FR-87).
//
// An artifact is a regular file of the session's project whose modification time lies inside one of the
// session's turns: from its turn_started to its turn_ended, plus 2 s. A turn with no turn_ended lasts to the
// next turn's start, or to now for the last one. It uses times, not git, so ignored files and files in a
// folder that is not a repository are found too. A file belongs to the newest turn whose window holds its
// time. Known limit: two sessions that run at once in one project see each other's files.
//
// The walk skips .git, the watcher's built-in folders (skipDirs), the project's watchSkip, and secret files
// and folders. It does not follow links. It stops at artifactWalkCap files. It holds no store connection: the
// turn spans are read first, then the folder is walked.

import (
	"context"
	"errors"
	"io/fs"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"acpcode/gateway/internal/jsonv"
	"acpcode/gateway/internal/store"
)

const (
	artifactWalkCap = 200000 // files visited before the walk stops (D-166)
	artifactMax     = 500    // artifacts returned (D-166)
	artifactGrace   = 2 * time.Second
)

// artifact is one listed file. mod is kept for the sort and is not sent.
type artifact struct {
	Path     string `json:"path"`
	Size     int64  `json:"size"`
	Modified string `json:"modified"`
	Turn     int    `json:"turn"`
	mod      time.Time
}

// turnWindow is the time span in which a file counts as made by one turn.
type turnWindow struct {
	turn       int
	start, end time.Time
}

// turnWindows turns the logged spans into windows. A span whose times do not parse is left out.
func turnWindows(spans []store.TurnSpan, now time.Time) []turnWindow {
	out := make([]turnWindow, 0, len(spans))
	for i, sp := range spans {
		start, err := time.Parse(browseTimeFormat, sp.Start)
		if err != nil {
			continue
		}
		var end time.Time
		switch {
		case sp.End != "":
			e, err := time.Parse(browseTimeFormat, sp.End)
			if err != nil {
				continue
			}
			end = e.Add(artifactGrace)
		case i+1 < len(spans):
			// A turn that never logged its end lasts until the next turn starts.
			next, err := time.Parse(browseTimeFormat, spans[i+1].Start)
			if err != nil {
				continue
			}
			end = next
		default:
			end = now // the open turn ends now
		}
		out = append(out, turnWindow{turn: sp.Turn, start: start, end: end})
	}
	return out
}

// windowOf returns the turn whose window holds t, the newest one first, or 0.
func windowOf(ws []turnWindow, t time.Time) int {
	for i := len(ws) - 1; i >= 0; i-- {
		if !t.Before(ws[i].start) && !t.After(ws[i].end) {
			return ws[i].turn
		}
	}
	return 0
}

// artifactsList answers _acpcode/artifacts/list. It needs exactly one of sessionId and runId.
func (s *Server) artifactsList(ctx context.Context, params *jsonv.Value) (any, *rpcError) {
	sid, hasSession := params.Get("sessionId").StringValue()
	rid, hasRun := params.Get("runId").StringValue()
	if hasSession == hasRun {
		return nil, invalidParams("give exactly one of sessionId and runId")
	}
	if hasRun {
		run, err := s.store.GetRun(ctx, rid)
		if err != nil {
			return nil, &rpcError{Code: rpcInternal, Message: "cannot read runs"}
		}
		if run == nil {
			return nil, invalidParams("unknown run")
		}
		if run.SessionID == "" {
			return nil, invalidParams("the run has no session")
		}
		sid = run.SessionID
	}
	pid, err := s.store.SessionProject(ctx, sid)
	if err != nil {
		return nil, &rpcError{Code: rpcInternal, Message: "cannot read sessions"}
	}
	if pid == "" {
		return nil, invalidParams("unknown session")
	}
	p, err := s.store.ProjectByID(ctx, pid)
	if err != nil || p == nil {
		return nil, &rpcError{Code: rpcInternal, Message: "cannot read projects"}
	}
	spans, err := s.store.TurnSpans(ctx, sid)
	if err != nil {
		return nil, &rpcError{Code: rpcInternal, Message: "cannot read sessions"}
	}
	ws := turnWindows(spans, time.Now())
	if len(ws) == 0 {
		return map[string]any{"projectId": p.ID, "artifacts": []artifact{}}, nil
	}
	found, truncated, err := walkArtifacts(ctx, p, ws)
	if err != nil {
		return nil, &rpcError{Code: rpcInternal, Message: "cannot walk the project folder"}
	}
	slices.SortFunc(found, func(a, b artifact) int {
		if c := b.mod.Compare(a.mod); c != 0 {
			return c
		}
		return strings.Compare(a.Path, b.Path)
	})
	if len(found) > artifactMax {
		found = found[:artifactMax]
		truncated = true
	}
	out := map[string]any{"projectId": p.ID, "artifacts": found}
	if truncated {
		out["truncated"] = true
	}
	return out, nil
}

// walkArtifacts lists the files of the project folder whose time is in a window. The walk does not use the
// store. A link is not followed, and a folder that is skipped is not entered.
func walkArtifacts(ctx context.Context, p *store.Project, ws []turnWindow) ([]artifact, bool, error) {
	root, err := realpath(p.Path)
	if err != nil {
		return nil, false, err
	}
	skip := newWatchSkipper(p.WatchSkip)
	found := []artifact{}
	visited := 0
	truncated := false
	err = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if cerr := ctx.Err(); cerr != nil {
			return cerr
		}
		if err != nil || path == root {
			return nil // an unreadable entry is passed over; the root is not an artifact
		}
		rel, rerr := filepath.Rel(root, path)
		if rerr != nil {
			return nil
		}
		rel = filepath.ToSlash(rel)
		if d.IsDir() {
			if strings.EqualFold(d.Name(), ".git") || skip.skips(d.Name(), rel) || isSecretFor(p.DenyPaths, rel) {
				return filepath.SkipDir
			}
			return nil
		}
		if !d.Type().IsRegular() || hasGitPart(rel) || isSecretFor(p.DenyPaths, rel) {
			return nil
		}
		visited++
		if visited > artifactWalkCap {
			truncated = true
			return fs.SkipAll
		}
		info, err := d.Info()
		if err != nil {
			return nil
		}
		turn := windowOf(ws, info.ModTime())
		if turn == 0 {
			return nil
		}
		found = append(found, artifact{Path: rel, Size: info.Size(), Modified: browseTime(info), Turn: turn, mod: info.ModTime()})
		return nil
	})
	if err != nil && !errors.Is(err, fs.SkipAll) {
		return nil, false, err
	}
	return found, truncated, nil
}
