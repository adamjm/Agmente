package server

// The host CLI's routine commands (`acpcode-gateway --config <file> routine put|list`, plan 10.16).
// `put` runs the socket's own save (saveRoutine), so the CLI and a phone check the same rules: the
// same name, schedule, servers, narrowing, limits and file size caps, and a new routine stays off until
// it is rehearsed. The CLI holds no lock on the running gateway's routine state, as the mcp-server
// CLI does not; the file writes are atomic, and a save that races the gateway is the owner's to avoid.

import (
	"context"
	"crypto/rand"
	"errors"

	"acpcode/gateway/internal/audit"
	"acpcode/gateway/internal/config"
	"acpcode/gateway/internal/jsonv"
	"acpcode/gateway/internal/store"
)

// PutRoutineCLI saves the routine described by raw, a JSON object of the same shape as
// `_acpcode/routines/save`. It returns the routine as the phone would see it, or a fixed refusal text.
func PutRoutineCLI(ctx context.Context, cfg *config.Config, db *store.Store, logger *audit.Logger, raw []byte) (any, error) {
	if cfg.Productivity == nil {
		return nil, errors.New("the productivity block is not configured: no routines")
	}
	v, err := jsonv.Parse(raw)
	if err != nil || v.Kind != jsonv.Object {
		return nil, errors.New("the routine must be one JSON object: nothing was saved")
	}
	// A bare server: saveRoutine uses only the config, the store and the audit log. It is not started,
	// so nothing else of a running gateway is opened or changed here.
	s := &Server{cfg: cfg, audit: logger, store: db, rand: rand.Reader}
	res, rerr := s.saveRoutine(ctx, audit.Who{}, v)
	if rerr != nil {
		return nil, errors.New(rerr.Message + ": nothing was saved")
	}
	return res, nil
}

// ListRoutinesCLI returns each routine's id, name, enabled state and current version.
func ListRoutinesCLI(ctx context.Context, db *store.Store) ([]map[string]any, error) {
	rows, err := db.ListRoutines(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]map[string]any, 0, len(rows))
	for _, r := range rows {
		out = append(out, map[string]any{
			"id": r.ID, "name": r.Name, "enabled": r.Enabled, "currentVersion": r.CurrentVersion,
		})
	}
	return out, nil
}
