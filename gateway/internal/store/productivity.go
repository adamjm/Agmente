package store

// The productivity area's tables (docs/design/productivity-area-plan.md, 4.1 and 4.2, schema 13):
// the workspace project's kind, the tool catalogue with its owner rules, and routines with their
// versions and runs. This file holds the typed methods. The rules themselves (what a rule means
// for a call, what a routine may do) belong to the packages that use these rows.

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
)

// Project kinds (projects.kind). A project of code has no kind: its column is NULL and it reads as
// "". KindCode is accepted on create as a name for that, and stored as NULL.
const (
	KindCode         = "code"
	KindProductivity = "productivity"
)

// Tool rules and classes (plan 4.2). A rule says what a call to the tool does: run unattended,
// wait for the owner (asks), or never run (off). A class says what the tool does to the world.
const (
	RuleRuns = "runs"
	RuleAsks = "asks"
	RuleOff  = "off"

	ClassRead   = "read"
	ClassChange = "change"
	ClassSend   = "send"
)

// Routine run triggers and states (plan 4.2).
const (
	TriggerSchedule  = "schedule"
	TriggerCatchUp   = "catch_up"
	TriggerManual    = "manual"
	TriggerRehearsal = "rehearsal"

	RunRunning = "running"
	RunDone    = "done"
	RunFailed  = "failed"
	RunMissed  = "missed"

	// PausedOnceDone is the paused reason of a once routine whose slot has run or was missed (D-169).
	PausedOnceDone = "once_done"
	RunSkipped     = "skipped"
)

// Errors. Each names a refusal; none carries a value from the request.
var (
	// ErrWorkspaceExists: a second project of kind productivity. The database enforces one.
	ErrWorkspaceExists = errors.New("a productivity workspace is already registered")
	// ErrStaleRevision: the rules changed since the caller read them. Nothing was written.
	ErrStaleRevision = errors.New("the tool rules changed since they were read")
	// ErrUnknownTool: a rule change names a tool the catalogue does not hold. Nothing was written.
	ErrUnknownTool = errors.New("unknown tool")
	// ErrRuleRefused: a send tool cannot be set to runs.
	ErrRuleRefused = errors.New("this rule is not allowed for this tool")
	// ErrIrreversible: a tool that is not marked reversible cannot be set to runs. It wraps
	// ErrRuleRefused.
	ErrIrreversible = fmt.Errorf("%w: irreversible", ErrRuleRefused)
	// ErrNotReviewed: a rule other than off needs the schema hash the owner reviewed, and it must be
	// the tool's current one. A tool that changed since review stays off.
	ErrNotReviewed = errors.New("the tool changed since it was reviewed")
	// ErrNoRoutine: the routine does not exist.
	ErrNoRoutine = errors.New("unknown routine")
	// ErrRunNotRunning: the run does not exist or is no longer running.
	ErrRunNotRunning = errors.New("the run is not running")
)

var (
	hexHash = regexp.MustCompile(`^[0-9a-f]{64}$`)
)

// ToolInput is one tool as the server listed it (tools/list). Text is untrusted.
type ToolInput struct {
	Name        string
	Title       string
	Description string
	InputSchema string
	SchemaHash  string // SHA-256 of name, description and input schema, computed by the caller
}

// Tool is one catalogue row. ReviewedHash is "" when the owner has not reviewed the tool.
type Tool struct {
	ServerID     string
	Name         string
	Title        string
	Description  string
	InputSchema  string
	SchemaHash   string
	Class        string
	Rule         string
	Reversible   bool // the owner says a call can be undone; false makes runs asks
	ReviewedHash string
	// OwnerOff is true when the owner set the tool to off (D-168, D-178): it stays off also after its
	// definition changes.
	OwnerOff  bool
	FirstSeen string
	Updated   string
	UpdatedBy string
}

// RuleChange sets one tool's rule. ReviewedHash is the schema hash the owner reviewed; a rule other
// than off is refused unless it equals the tool's current schema hash. Class is the owner's class
// for the tool: read, change or send, or "" to keep the stored one.
type RuleChange struct {
	Name         string
	Rule         string
	ReviewedHash string
	Class        string
	// Reversible is the owner's flag for the tool; nil keeps the stored one, and clears it when the
	// class changes. Turning it on needs the current schema hash in ReviewedHash. A tool that is not
	// reversible cannot be set to runs.
	Reversible *bool
}

// UpsertTools records a server's tools. A tool new to the catalogue gets rule asks and class change,
// and no reviewed hash (D-178: a new tool asks; off is only the owner's choice), unless a restriction
// was kept for it when the server's rules were forgotten. A tool already there keeps its rule, class and reviewed hash, and takes the
// new title, description, schema and schema hash. It returns how many tools were new. The whole list
// is one transaction. A tool the server no longer lists is left in place.
func (s *Store) UpsertTools(ctx context.Context, serverID string, tools []ToolInput, at, by string) (int, error) {
	if serverID == "" {
		return 0, errors.New("a server id is required")
	}
	seen := map[string]bool{}
	for _, t := range tools {
		if t.Name == "" {
			return 0, errors.New("a tool name is required")
		}
		// An empty hash would equal an empty reviewed hash.
		if t.SchemaHash == "" {
			return 0, fmt.Errorf("tool %q has no schema hash", t.Name)
		}
		if seen[t.Name] {
			return 0, fmt.Errorf("tool %q is listed twice", t.Name)
		}
		seen[t.Name] = true
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO tool_sources (server_id) VALUES (?)`, serverID); err != nil {
		return 0, err
	}
	added := 0
	for _, t := range tools {
		var stored string
		err := tx.QueryRowContext(ctx, `SELECT schema_hash FROM tool_catalog WHERE server_id = ? AND tool_name = ?`, serverID, t.Name).Scan(&stored)
		switch {
		case errors.Is(err, sql.ErrNoRows):
			class, rule, off, err := markedDefault(ctx, tx, serverID, t.Name)
			if err != nil {
				return 0, err
			}
			if _, err := tx.ExecContext(ctx,
				`INSERT INTO tool_catalog (server_id, tool_name, title, description, input_schema, schema_hash, class, rule, reversible, reviewed_hash, owner_off, first_seen, updated, updated_by)
				 VALUES (?, ?, ?, ?, ?, ?, ?, ?, 0, NULL, ?, ?, ?, ?)`,
				serverID, t.Name, t.Title, t.Description, t.InputSchema, t.SchemaHash, class, rule, off, at, at, by); err != nil {
				return 0, err
			}
			added++
		case err != nil:
			return 0, err
		default:
			// updated and updated_by move only when the hash moved, so a re-list changes nothing.
			if _, err := tx.ExecContext(ctx,
				`UPDATE tool_catalog SET title = ?, description = ?, input_schema = ?,
				   updated = CASE WHEN schema_hash <> ? THEN ? ELSE updated END,
				   updated_by = CASE WHEN schema_hash <> ? THEN ? ELSE updated_by END,
				   schema_hash = ?,
				   reversible = CASE WHEN schema_hash <> ? THEN 0 ELSE reversible END,
				   rule = CASE WHEN schema_hash <> ? AND rule = 'runs' THEN 'asks' ELSE rule END
				 WHERE server_id = ? AND tool_name = ?`,
				t.Title, t.Description, t.InputSchema, t.SchemaHash, at, t.SchemaHash, by, t.SchemaHash, t.SchemaHash, t.SchemaHash, serverID, t.Name); err != nil {
				return 0, err
			}
		}
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	return added, nil
}

// ListTools returns a server's catalogue, by tool name. It is empty for a server with no tools.
func (s *Store) ListTools(ctx context.Context, serverID string) ([]Tool, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT server_id, tool_name, title, description, input_schema, schema_hash, class, rule, reversible, COALESCE(reviewed_hash, ''), owner_off, first_seen, updated, updated_by
		 FROM tool_catalog WHERE server_id = ? ORDER BY tool_name`, serverID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Tool{}
	for rows.Next() {
		var t Tool
		if err := rows.Scan(&t.ServerID, &t.Name, &t.Title, &t.Description, &t.InputSchema, &t.SchemaHash, &t.Class, &t.Rule, &t.Reversible, &t.ReviewedHash, &t.OwnerOff, &t.FirstSeen, &t.Updated, &t.UpdatedBy); err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// SourceRevision is the server's rules revision: 0 until the first change, then +1 per change.
func (s *Store) SourceRevision(ctx context.Context, serverID string) (int64, error) {
	return sourceRevision(ctx, s.db, serverID)
}

func sourceRevision(ctx context.Context, q queryer, serverID string) (int64, error) {
	var rev int64
	err := q.QueryRowContext(ctx, `SELECT rules_revision FROM tool_sources WHERE server_id = ?`, serverID).Scan(&rev)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil
	}
	return rev, err
}

// SetToolRules applies a batch of rule changes to one server, all or nothing. revision must equal
// the server's current rules revision, or the call returns ErrStaleRevision and changes nothing. A
// batch that names an unknown tool, repeats a tool, gives a rule outside runs, asks and off, sets a
// send tool to runs, or sets a rule other than off without the tool's current hash returns an error
// and changes nothing. On success the revision goes up by one and is returned. An empty batch
// changes nothing and returns the current revision.
func (s *Store) SetToolRules(ctx context.Context, serverID string, revision int64, changes []RuleChange, at, by string) (int64, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	cur, err := sourceRevision(ctx, tx, serverID)
	if err != nil {
		return 0, err
	}
	if cur != revision {
		return cur, ErrStaleRevision
	}
	if len(changes) == 0 {
		return cur, nil
	}
	seen := map[string]bool{}
	for _, c := range changes {
		if c.Name == "" {
			return cur, errors.New("a tool name is required")
		}
		if seen[c.Name] {
			return cur, fmt.Errorf("tool %q is set twice", c.Name)
		}
		seen[c.Name] = true
		switch c.Rule {
		case RuleRuns, RuleAsks, RuleOff:
		default:
			return cur, fmt.Errorf("the rule for %q must be runs, asks or off", c.Name)
		}
		var class, schemaHash string
		var reversible bool
		err := tx.QueryRowContext(ctx, `SELECT class, schema_hash, reversible FROM tool_catalog WHERE server_id = ? AND tool_name = ?`, serverID, c.Name).Scan(&class, &schemaHash, &reversible)
		if errors.Is(err, sql.ErrNoRows) {
			return cur, fmt.Errorf("%w: %q", ErrUnknownTool, c.Name)
		}
		if err != nil {
			return cur, err
		}
		storedClass, wasReversible := class, reversible
		switch c.Class {
		case "":
		case ClassRead, ClassChange, ClassSend:
			class = c.Class
		default:
			return cur, fmt.Errorf("the class for %q must be read, change or send", c.Name)
		}
		if c.Rule != RuleOff && class != ClassRead && class != ClassChange && class != ClassSend {
			return cur, fmt.Errorf("%w: %q has an unknown class", ErrRuleRefused, c.Name)
		}
		if c.Rule == RuleRuns && class == ClassSend {
			return cur, fmt.Errorf("%w: %q is a send tool", ErrRuleRefused, c.Name)
		}
		switch {
		case c.Reversible != nil:
			reversible = *c.Reversible
			// The owner can turn the flag on only for the definition they reviewed, also with rule off.
			if reversible && !wasReversible && (schemaHash == "" || c.ReviewedHash != schemaHash) {
				return cur, fmt.Errorf("%w: %q", ErrNotReviewed, c.Name)
			}
		case class != storedClass:
			// The flag was set for the old class (the migration sets it for read tools).
			reversible = false
		}
		if c.Rule == RuleRuns && !reversible {
			return cur, fmt.Errorf("%w: %q is not reversible", ErrIrreversible, c.Name)
		}
		if c.Rule != RuleOff && (schemaHash == "" || c.ReviewedHash != schemaHash) {
			return cur, fmt.Errorf("%w: %q", ErrNotReviewed, c.Name)
		}
		var reviewed any
		if c.ReviewedHash != "" {
			reviewed = c.ReviewedHash
		}
		if _, err := tx.ExecContext(ctx,
			`UPDATE tool_catalog SET class = ?, rule = ?, reversible = ?, reviewed_hash = ?, owner_off = ?, updated = ?, updated_by = ? WHERE server_id = ? AND tool_name = ?`,
			class, c.Rule, reversible, reviewed, c.Rule == RuleOff, at, by, serverID, c.Name); err != nil {
			return cur, err
		}
	}
	next := cur + 1
	if _, err := tx.ExecContext(ctx, `UPDATE tool_sources SET rules_revision = ? WHERE server_id = ?`, next, serverID); err != nil {
		return cur, err
	}
	if err := tx.Commit(); err != nil {
		return cur, err
	}
	return next, nil
}

// markID is the key of the restrictions kept for one server id.
func markID(serverID string) string { return "id:" + serverID }

// markedDefault is what a tool new to the catalogue gets: class change and rule asks, or the
// restrictions kept for it.
func markedDefault(ctx context.Context, tx *sql.Tx, serverID, tool string) (class, rule string, off bool, err error) {
	var send bool
	err = tx.QueryRowContext(ctx, `SELECT send, owner_off FROM tool_marks WHERE mark_key = ? AND tool_name = ?`, markID(serverID), tool).Scan(&send, &off)
	if errors.Is(err, sql.ErrNoRows) {
		err = nil
	}
	class, rule = ClassChange, RuleAsks
	if send {
		class = ClassSend
	}
	if off {
		rule = RuleOff
	}
	return class, rule, off, err
}

// ForgetServer removes a server's catalogue and rules. Call it when a server is removed, or when
// its URL or command changes, so a different server under the same id cannot inherit what was
// allowed: the next UpsertTools lists every tool as new, and it asks. Only the restrictions stay, the
// send class and off, so no socket change can lift them (D-178). They are kept for the server's id,
// and under each key given (they name the server across a remove and an add, AdoptMarks). The rules
// revision goes up and is never reset, so a change prepared before this call stays stale.
func (s *Store) ForgetServer(ctx context.Context, serverID string, keys ...string) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	// The catalogue is what the owner sees and last set, so it replaces what was kept before. A tool
	// that was not listed since the last forget keeps what is under the id.
	for _, key := range append([]string{markID(serverID)}, keys...) {
		if _, err := tx.ExecContext(ctx, copyMarks, key, markID(serverID)); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx,
			`INSERT OR REPLACE INTO tool_marks (mark_key, tool_name, send, owner_off)
			 SELECT ?, tool_name, class = 'send', owner_off FROM tool_catalog WHERE server_id = ?`, key, serverID); err != nil {
			return err
		}
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM tool_marks WHERE send = 0 AND owner_off = 0`); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM tool_catalog WHERE server_id = ?`, serverID); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx,
		`UPDATE tool_sources SET rules_revision = rules_revision + 1, reachable = NULL, error_code = NULL, since = NULL, checked = NULL
		 WHERE server_id = ?`, serverID); err != nil {
		return err
	}
	// The cached records of the server go with its catalogue (plan 13.2).
	if _, err := tx.ExecContext(ctx, `DELETE FROM items WHERE server_id = ?`, serverID); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM item_sources WHERE server_id = ?`, serverID); err != nil {
		return err
	}
	return tx.Commit()
}

// copyMarks copies the marks of one key (the second argument) to another, the stricter value winning.
const copyMarks = `INSERT INTO tool_marks (mark_key, tool_name, send, owner_off)
	SELECT ?, tool_name, send, owner_off FROM tool_marks WHERE mark_key = ?
	ON CONFLICT (mark_key, tool_name) DO UPDATE SET send = max(send, excluded.send), owner_off = max(owner_off, excluded.owner_off)`

// SetAllOff sets every tool of a server to off, as the owner's off: for code that changed under an
// approval (D-165, D-171).
func (s *Store) SetAllOff(ctx context.Context, serverID string) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	res, err := tx.ExecContext(ctx, `UPDATE tool_catalog SET rule = 'off', owner_off = 1, reversible = 0 WHERE server_id = ?`, serverID)
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil || n == 0 {
		return err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE tool_sources SET rules_revision = rules_revision + 1 WHERE server_id = ?`, serverID); err != nil {
		return err
	}
	return tx.Commit()
}

// AdoptMarks gives a server the restrictions kept under the keys: the send class and off of a server
// with the same name or program that was removed (ForgetServer). Call it when the server is added.
func (s *Store) AdoptMarks(ctx context.Context, serverID string, keys ...string) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, key := range keys {
		if _, err := tx.ExecContext(ctx, copyMarks, markID(serverID), key); err != nil {
			return err
		}
	}
	// A list that already happened takes them too.
	for _, q := range []string{
		`UPDATE tool_catalog SET class = 'send', rule = CASE rule WHEN 'runs' THEN 'asks' ELSE rule END
		 WHERE server_id = ? AND tool_name IN (SELECT tool_name FROM tool_marks WHERE mark_key = ? AND send = 1)`,
		`UPDATE tool_catalog SET rule = 'off', owner_off = 1
		 WHERE server_id = ? AND tool_name IN (SELECT tool_name FROM tool_marks WHERE mark_key = ? AND owner_off = 1)`,
	} {
		if _, err := tx.ExecContext(ctx, q, serverID, markID(serverID)); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// Routine is one routine's definition. Schedule, Limits and the rule map are stored as JSON; the
// routine package decides what they mean. CurrentVersion and RehearsedVersion are kept by the store
// (AddRoutineVersion); PutRoutine does not change them after the first write.
type Routine struct {
	ID               string
	Name             string
	Enabled          bool
	PausedReason     string // "", owner, edited, rules_changed or once_done (D-169)
	Schedule         string // JSON {days, times}
	Timezone         string // IANA name
	Runner           string
	ServerIDs        []string
	Narrow           map[string]string // "<serverId>/<tool>" to asks or off; a routine may only narrow
	Limits           string            // JSON, "" for none
	CurrentVersion   int64
	RehearsedVersion int64
	Created          string
	Updated          string
}

// RoutineVersion is one saved version of a routine's files. The files are kept outside the
// database (plan 4.3); this row holds their hash.
type RoutineVersion struct {
	RoutineID   string
	Version     int64
	SHA256      string
	Note        string
	Created     string
	RehearsedAt string
}

// PutRoutine creates a routine or replaces its definition. It keeps CurrentVersion and
// RehearsedVersion, and Created, for a routine that exists.
func (s *Store) PutRoutine(ctx context.Context, r Routine) error {
	if r.ID == "" {
		return errors.New("a routine id is required")
	}
	if !json.Valid([]byte(r.Schedule)) {
		return errors.New("the schedule must be JSON")
	}
	switch r.PausedReason {
	case "", "owner", "edited", "rules_changed", PausedOnceDone:
	default:
		return errors.New("the paused reason must be owner, edited or rules_changed")
	}
	var limits any
	if r.Limits != "" {
		if !json.Valid([]byte(r.Limits)) {
			return errors.New("the limits must be JSON")
		}
		limits = r.Limits
	}
	for k, v := range r.Narrow {
		if v != RuleAsks && v != RuleOff {
			return fmt.Errorf("a routine may only narrow a rule: %q must be asks or off", k)
		}
	}
	servers, err := json.Marshal(nonNilStrings(r.ServerIDs))
	if err != nil {
		return err
	}
	narrow, err := json.Marshal(nonNilMap(r.Narrow))
	if err != nil {
		return err
	}
	var paused any
	if r.PausedReason != "" {
		paused = r.PausedReason
	}
	enabled := 0
	if r.Enabled {
		enabled = 1
	}
	_, err = s.db.ExecContext(ctx,
		`INSERT INTO routines (id, name, enabled, paused_reason, schedule, timezone, runner, server_ids, narrow, limits, current_version, rehearsed_version, created, updated)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 0, 0, ?, ?)
		 ON CONFLICT (id) DO UPDATE SET name = excluded.name, enabled = excluded.enabled, paused_reason = excluded.paused_reason,
		   schedule = excluded.schedule, timezone = excluded.timezone, runner = excluded.runner, server_ids = excluded.server_ids,
		   narrow = excluded.narrow, limits = excluded.limits, updated = excluded.updated`,
		r.ID, r.Name, enabled, paused, r.Schedule, r.Timezone, r.Runner, string(servers), string(narrow), limits, r.Created, r.Updated)
	return err
}

func nonNilStrings(v []string) []string {
	if v == nil {
		return []string{}
	}
	return v
}

func nonNilMap(v map[string]string) map[string]string {
	if v == nil {
		return map[string]string{}
	}
	return v
}

const routineColumns = `id, name, enabled, COALESCE(paused_reason, ''), schedule, timezone, runner, server_ids, narrow, COALESCE(limits, ''), current_version, rehearsed_version, created, updated`

func scanRoutine(row interface{ Scan(...any) error }) (Routine, error) {
	var r Routine
	var enabled int
	var servers, narrow string
	if err := row.Scan(&r.ID, &r.Name, &enabled, &r.PausedReason, &r.Schedule, &r.Timezone, &r.Runner, &servers, &narrow, &r.Limits, &r.CurrentVersion, &r.RehearsedVersion, &r.Created, &r.Updated); err != nil {
		return Routine{}, err
	}
	r.Enabled = enabled == 1
	if err := json.Unmarshal([]byte(servers), &r.ServerIDs); err != nil {
		return Routine{}, fmt.Errorf("stored server list of routine %s: %w", r.ID, err)
	}
	if err := json.Unmarshal([]byte(narrow), &r.Narrow); err != nil {
		return Routine{}, fmt.Errorf("stored narrow rules of routine %s: %w", r.ID, err)
	}
	return r, nil
}

// GetRoutine returns the routine with this id, or nil.
func (s *Store) GetRoutine(ctx context.Context, id string) (*Routine, error) {
	r, err := scanRoutine(s.db.QueryRowContext(ctx, `SELECT `+routineColumns+` FROM routines WHERE id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &r, nil
}

// ListRoutines returns every routine, oldest first.
func (s *Store) ListRoutines(ctx context.Context) ([]Routine, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+routineColumns+` FROM routines ORDER BY created, id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Routine{}
	for rows.Next() {
		r, err := scanRoutine(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// AddRoutineVersion saves a new version of a routine and makes it the current one. Versions count
// up from 1. A version after the first is an edit: it disables the routine with paused reason
// "edited" (D-144). It returns the new version number. The sha256 must be 64 lowercase hex digits.
func (s *Store) AddRoutineVersion(ctx context.Context, routineID string, v RoutineVersion) (int64, error) {
	if !hexHash.MatchString(v.SHA256) {
		return 0, errors.New("the version hash must be 64 lowercase hex digits")
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	var cur int64
	err = tx.QueryRowContext(ctx, `SELECT current_version FROM routines WHERE id = ?`, routineID).Scan(&cur)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, ErrNoRoutine
	}
	if err != nil {
		return 0, err
	}
	next := cur + 1
	if _, err := tx.ExecContext(ctx,
		`INSERT INTO routine_versions (routine_id, version, sha256, note, created) VALUES (?, ?, ?, ?, ?)`,
		routineID, next, v.SHA256, v.Note, v.Created); err != nil {
		return 0, err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE routines SET current_version = ?1, updated = ?2,
		   enabled = CASE WHEN ?1 > 1 THEN 0 ELSE enabled END,
		   paused_reason = CASE WHEN ?1 > 1 THEN 'edited' ELSE paused_reason END
		 WHERE id = ?3`, next, v.Created, routineID); err != nil {
		return 0, err
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	return next, nil
}

// RoutineVersions lists a routine's versions, oldest first.
func (s *Store) RoutineVersions(ctx context.Context, routineID string) ([]RoutineVersion, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT routine_id, version, sha256, note, created, COALESCE(rehearsed_at, '') FROM routine_versions WHERE routine_id = ? ORDER BY version`, routineID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []RoutineVersion{}
	for rows.Next() {
		var v RoutineVersion
		if err := rows.Scan(&v.RoutineID, &v.Version, &v.SHA256, &v.Note, &v.Created, &v.RehearsedAt); err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

// Run is one routine run. Slot is the scheduled time it is for, so one slot gives one run.
type Run struct {
	ID        string
	RoutineID string
	Slot      string
	Trigger   string
	Version   int64
	State     string
	SessionID string
	Started   string
	Ended     string
	ErrorCode string
	ErrorText string
	Counts    string // JSON, "" for none
}

// RunEnd is how a running run ends.
type RunEnd struct {
	State     string // done, failed, missed or skipped; never running
	Ended     string
	ErrorCode string // a fixed code, never content
	ErrorText string
	Counts    string // JSON, "" for none
}

func validTrigger(t string) bool {
	switch t {
	case TriggerSchedule, TriggerCatchUp, TriggerManual, TriggerRehearsal:
		return true
	}
	return false
}

func validRunState(st string) bool {
	switch st {
	case RunRunning, RunDone, RunFailed, RunMissed, RunSkipped:
		return true
	}
	return false
}

// InsertRun records a run before it starts. It returns false, with no error, when a run already
// holds the same routine and slot: the slot was taken, and nothing is written. A run of an unknown
// routine is an error (foreign key).
func (s *Store) InsertRun(ctx context.Context, r Run) (bool, error) {
	if r.ID == "" || r.RoutineID == "" || r.Slot == "" {
		return false, errors.New("a run needs an id, a routine and a slot")
	}
	if !validTrigger(r.Trigger) {
		return false, fmt.Errorf("unknown run trigger %q", r.Trigger)
	}
	if !validRunState(r.State) {
		return false, fmt.Errorf("unknown run state %q", r.State)
	}
	res, err := s.db.ExecContext(ctx,
		`INSERT INTO routine_runs (id, routine_id, slot, trigger, version, state, session_id, started, ended, error_code, error_text, counts)
		 VALUES (?, ?, ?, ?, ?, ?, NULLIF(?, ''), ?, NULLIF(?, ''), NULLIF(?, ''), NULLIF(?, ''), NULLIF(?, ''))
		 ON CONFLICT (routine_id, slot) DO NOTHING`,
		r.ID, r.RoutineID, r.Slot, r.Trigger, r.Version, r.State, r.SessionID, r.Started, r.Ended, r.ErrorCode, r.ErrorText, r.Counts)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n == 1, err
}

// SetRunSession records the session a running run started. It is refused once the run has ended.
func (s *Store) SetRunSession(ctx context.Context, id, sessionID string) error {
	res, err := s.db.ExecContext(ctx, `UPDATE routine_runs SET session_id = ? WHERE id = ? AND state = ?`, sessionID, id, RunRunning)
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil || n == 0 {
		if err != nil {
			return err
		}
		return ErrRunNotRunning
	}
	return nil
}

// FinishRun ends a running run once. A run that is not running (unknown, or already ended) gives
// ErrRunNotRunning and changes nothing. The end state may not be running.
func (s *Store) FinishRun(ctx context.Context, id string, end RunEnd) error {
	switch end.State {
	case RunDone, RunFailed, RunMissed, RunSkipped:
	default:
		return fmt.Errorf("a run cannot end as %q", end.State)
	}
	if end.Ended == "" {
		return errors.New("a run needs an end time")
	}
	res, err := s.db.ExecContext(ctx,
		`UPDATE routine_runs SET state = ?, ended = ?, error_code = NULLIF(?, ''), error_text = NULLIF(?, ''), counts = NULLIF(?, '')
		 WHERE id = ? AND state = ?`,
		end.State, end.Ended, end.ErrorCode, end.ErrorText, end.Counts, id, RunRunning)
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil || n == 0 {
		if err != nil {
			return err
		}
		return ErrRunNotRunning
	}
	return nil
}

const runColumns = `id, routine_id, slot, trigger, version, state, COALESCE(session_id, ''), started, COALESCE(ended, ''), COALESCE(error_code, ''), COALESCE(error_text, ''), COALESCE(counts, '')`

func scanRun(row interface{ Scan(...any) error }) (Run, error) {
	var r Run
	err := row.Scan(&r.ID, &r.RoutineID, &r.Slot, &r.Trigger, &r.Version, &r.State, &r.SessionID, &r.Started, &r.Ended, &r.ErrorCode, &r.ErrorText, &r.Counts)
	return r, err
}

// GetRun returns the run with this id, or nil.
func (s *Store) GetRun(ctx context.Context, id string) (*Run, error) {
	r, err := scanRun(s.db.QueryRowContext(ctx, `SELECT `+runColumns+` FROM routine_runs WHERE id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &r, nil
}

// RunsByRoutine lists a routine's runs, newest first.
func (s *Store) RunsByRoutine(ctx context.Context, routineID string) ([]Run, error) {
	return s.runRows(ctx, `SELECT `+runColumns+` FROM routine_runs WHERE routine_id = ? ORDER BY started DESC, id`, routineID)
}

// RunningRuns lists every run still marked running, oldest first. After a restart these are runs
// that ended with the gateway; the caller decides what to do with them.
func (s *Store) RunningRuns(ctx context.Context) ([]Run, error) {
	return s.runRows(ctx, `SELECT `+runColumns+` FROM routine_runs WHERE state = ? ORDER BY started, id`, RunRunning)
}

func (s *Store) runRows(ctx context.Context, query string, args ...any) ([]Run, error) {
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Run{}
	for rows.Next() {
		r, err := scanRun(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// WorkspaceProject returns the productivity workspace, or nil when none is registered.
func (s *Store) WorkspaceProject(ctx context.Context) (*Project, error) {
	return s.projectWhere(ctx, s.db, `kind = ?`, KindProductivity)
}
