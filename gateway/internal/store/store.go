// Package store is the gateway's SQLite database (D-023): the event log (FR-18) and, in later
// tasks, projects, sessions, read markers and approvals (PLAN phase 3 notes).
//
// It uses modernc.org/sqlite, a pure-Go SQLite, so the gateway stays one binary with no cgo.
// WAL with synchronous=NORMAL: a committed event survives a gateway crash or SIGKILL (NFR-7);
// on power loss the last transactions before the loss may be rolled back (SQLite WAL docs).
package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	_ "modernc.org/sqlite" // registers the "sqlite" driver
)

// SchemaVersion is stored in PRAGMA user_version.
const SchemaVersion = 27

var schemaV1 = []string{
	`CREATE TABLE projects (
		id TEXT PRIMARY KEY,
		name TEXT NOT NULL,
		path TEXT NOT NULL UNIQUE,
		default_mode TEXT,
		created TEXT NOT NULL
	)`,
	`CREATE TABLE sessions (
		session_id TEXT PRIMARY KEY,
		project_id TEXT NOT NULL REFERENCES projects(id),
		title TEXT,
		status TEXT NOT NULL,
		last_activity TEXT NOT NULL,
		created TEXT NOT NULL
	)`,
	`CREATE TABLE events (
		session_id TEXT NOT NULL,
		seq INTEGER NOT NULL,
		ts TEXT NOT NULL,
		kind TEXT NOT NULL,
		message TEXT NOT NULL,
		PRIMARY KEY (session_id, seq)
	) WITHOUT ROWID`,
	`CREATE TABLE reads (
		identity TEXT NOT NULL,
		session_id TEXT NOT NULL,
		last_seen_seq INTEGER NOT NULL,
		PRIMARY KEY (identity, session_id)
	) WITHOUT ROWID`,
	`CREATE TABLE approvals (
		id TEXT PRIMARY KEY,
		session_id TEXT NOT NULL,
		agent_request_id TEXT NOT NULL,
		tool_call TEXT NOT NULL,
		options TEXT NOT NULL,
		since TEXT NOT NULL,
		answered_by TEXT,
		outcome TEXT
	)`,
}

// schemaV2 adds the turn snapshots (D-036).
var schemaV2 = []string{
	`CREATE TABLE snapshots (
		session_id TEXT NOT NULL,
		turn INTEGER NOT NULL,
		start_tree TEXT,
		end_tree TEXT,
		PRIMARY KEY (session_id, turn)
	) WITHOUT ROWID`,
}

// schemaV3 adds a project's own deny-list entries (D-050): a JSON array, NULL when none.
var schemaV3 = []string{
	`ALTER TABLE projects ADD COLUMN deny_paths TEXT`,
}

// schemaV4 adds the push device tokens (D-052): one token per identity and device.
var schemaV4 = []string{
	`CREATE TABLE push_tokens (
		identity TEXT NOT NULL,
		device TEXT NOT NULL,
		token TEXT NOT NULL,
		environment TEXT NOT NULL,
		updated TEXT NOT NULL,
		PRIMARY KEY (identity, device)
	) WITHOUT ROWID`,
}

// schemaV9 adds the project's runner (multi-runner): the id of one agent in the gateway config.
// Existing rows stay NULL until the gateway starts and assigns its configured default runner once
// (AssignUnsetRunners), so a project keeps the agent it was made with.
var schemaV9 = []string{
	`ALTER TABLE projects ADD COLUMN runner TEXT`,
}

// schemaV10 adds the project's auto-approve switch (D-124): 1 means the gateway answers the
// project's permission requests with an allow option. NULL and 0 mean it asks the phone.
var schemaV10 = []string{
	`ALTER TABLE projects ADD COLUMN auto_approve INTEGER`,
}

// schemaV11 adds the per-session runner and the separate worktree (D-125). sessions.runner is the
// id of the agent a session runs on; NULL means the project's runner (every session made before
// this version). projects.parent_id and projects.branch mark a worktree project: a folder made with
// `git worktree add` for one session's runner, a child of the project it was made from.
var schemaV11 = []string{
	`ALTER TABLE sessions ADD COLUMN runner TEXT`,
	`ALTER TABLE projects ADD COLUMN parent_id TEXT`,
	`ALTER TABLE projects ADD COLUMN branch TEXT`,
}

// schemaV12 adds the per-session auto-approve setting (D-124 amended). sessions.auto_approve is
// NULL to inherit the project's switch, 1 to answer the session's permission requests with an
// allow option, and 0 to ask the phone even when the project is on. Every session made before
// this version reads as inherit.
var schemaV12 = []string{
	`ALTER TABLE sessions ADD COLUMN auto_approve INTEGER`,
}

// schemaV18 adds the owner's reversible flag to each tool (FR-83, T-109, D-160). A tool is not
// reversible until the owner says so, so an existing change or send tool that was Runs becomes Asks.
// Read tools reviewed as they are now are reversible: they change nothing, so a working read-only
// setup keeps its Runs.
var schemaV18 = []string{
	`ALTER TABLE tool_catalog ADD COLUMN reversible INTEGER NOT NULL DEFAULT 0`,
	`UPDATE tool_catalog SET reversible = 1 WHERE class = 'read' AND reviewed_hash = schema_hash`,
	`UPDATE tool_catalog SET rule = 'asks' WHERE rule = 'runs' AND reversible = 0`,
}

// schemaV23 records that the owner set a tool to off (D-168). Until now an off tool with no reviewed
// hash was either new or set off, and the two could not be told apart. A coding session holds a tool
// nobody has reviewed and refuses one the owner turned off. Rows that are off and carry a reviewed hash
// were set off by the owner, so they are marked; the others stay unmarked and are held, which is the
// safe side.
var schemaV23 = []string{
	`ALTER TABLE tool_catalog ADD COLUMN owner_off INTEGER NOT NULL DEFAULT 0`,
	`UPDATE tool_catalog SET owner_off = 1 WHERE rule = 'off' AND reviewed_hash IS NOT NULL`,
}

// schemaV25 makes the stored rule mean what the owner chose (D-178). Until now a tool nobody had
// reviewed was stored as off, and off meant two things: "never looked at" and "the owner set it off".
// A new tool now asks, so a row is off only when the owner set it off. This turns the other off rows
// into asks. A row stays off when anything shows that a person, or an import of changed code, may have
// set it off: a change after its first sight (updated is later than first_seen), an owner's identity in
// updated_by (the phone writes identity/device), an import's, or a class or reversible flag that
// only the owner gives. A row whose schema changed after its first sight stays off too: that is the
// safe side, and the owner can set it to ask. A host command that set a row off in the same second as
// its first sight, giving nothing else, cannot be told from a new row.
//
// tool_marks keeps a tool's restrictions (the send class, and off) when a server's rules are
// forgotten, and proposal_tool keeps the definition a stored proposal was made for.
var schemaV25 = []string{
	`UPDATE tool_catalog SET owner_off = 1 WHERE rule = 'off' AND owner_off = 0 AND (updated <> first_seen OR updated_by LIKE '%/%' OR updated_by = 'agent_import' OR class <> 'change' OR reversible = 1)`,
	`UPDATE tool_catalog SET rule = 'asks' WHERE rule = 'off' AND owner_off = 0`,
	`CREATE TABLE IF NOT EXISTS tool_marks (mark_key TEXT NOT NULL, tool_name TEXT NOT NULL, send INTEGER NOT NULL, owner_off INTEGER NOT NULL, PRIMARY KEY (mark_key, tool_name)) WITHOUT ROWID`,
	`CREATE TABLE IF NOT EXISTS proposal_tool (proposal_id TEXT PRIMARY KEY, schema_hash TEXT NOT NULL) WITHOUT ROWID`,
}

// schemaV22 adds two partial indexes on the event log (docs/design/goals-build-plan.md, phase 23).
// The sessions index counts a session's turn_ended events for each row, and the tail subscribe
// finds turn_started events; without these, both read every event of the session. Each index holds
// only its own kind, so it is small. CREATE INDEX reads the table once: on a log of 500,000 events
// this is a few seconds, inside the migration's transaction (T-120 measures it).
var schemaV22 = []string{
	`CREATE INDEX IF NOT EXISTS events_turn_ended ON events(session_id, seq) WHERE kind = 'turn_ended'`,
	`CREATE INDEX IF NOT EXISTS events_turn_started ON events(session_id, seq) WHERE kind = 'turn_started'`,
}

// schemaV21 records the sessions whose writes are always held for the owner (_acpcode/productivity/plan):
// the mark must outlive an idle stop and a restart, or a reload would give the session its Runs tools.
var schemaV21 = []string{
	`CREATE TABLE IF NOT EXISTS ask_sessions (session_id TEXT PRIMARY KEY) WITHOUT ROWID`,
}

// schemaV13 adds the productivity area's storage (docs/design/productivity-area-plan.md, 4.1 and
// 4.2): projects.kind (NULL is code; "productivity" marks the one workspace, enforced by a partial
// unique index), the tool catalogue and its rules, and routines with their versions and runs.
var schemaV13 = []string{
	`ALTER TABLE projects ADD COLUMN kind TEXT`,
	`CREATE UNIQUE INDEX projects_one_workspace ON projects(kind) WHERE kind = 'productivity'`,
	`CREATE TABLE tool_catalog (
		server_id TEXT NOT NULL,
		tool_name TEXT NOT NULL,
		title TEXT NOT NULL DEFAULT '',
		description TEXT NOT NULL DEFAULT '',
		input_schema TEXT NOT NULL DEFAULT '',
		schema_hash TEXT NOT NULL,
		class TEXT NOT NULL DEFAULT 'change',
		rule TEXT NOT NULL DEFAULT 'off',
		reviewed_hash TEXT,
		first_seen TEXT NOT NULL,
		updated TEXT NOT NULL,
		updated_by TEXT NOT NULL DEFAULT '',
		PRIMARY KEY (server_id, tool_name)
	) WITHOUT ROWID`,
	`CREATE TABLE tool_sources (
		server_id TEXT PRIMARY KEY,
		rules_revision INTEGER NOT NULL DEFAULT 0,
		reachable INTEGER,
		error_code TEXT,
		since TEXT,
		checked TEXT
	) WITHOUT ROWID`,
	`CREATE TABLE routines (
		id TEXT PRIMARY KEY,
		name TEXT NOT NULL,
		enabled INTEGER NOT NULL DEFAULT 0,
		paused_reason TEXT,
		schedule TEXT NOT NULL,
		timezone TEXT NOT NULL,
		runner TEXT NOT NULL,
		server_ids TEXT NOT NULL,
		narrow TEXT NOT NULL,
		limits TEXT,
		current_version INTEGER NOT NULL DEFAULT 0,
		rehearsed_version INTEGER NOT NULL DEFAULT 0,
		created TEXT NOT NULL,
		updated TEXT NOT NULL
	)`,
	`CREATE TABLE routine_versions (
		routine_id TEXT NOT NULL REFERENCES routines(id),
		version INTEGER NOT NULL,
		sha256 TEXT NOT NULL,
		note TEXT NOT NULL DEFAULT '',
		created TEXT NOT NULL,
		rehearsed_at TEXT,
		PRIMARY KEY (routine_id, version)
	)`,
	`CREATE TABLE routine_runs (
		id TEXT PRIMARY KEY,
		routine_id TEXT NOT NULL REFERENCES routines(id),
		slot TEXT NOT NULL,
		trigger TEXT NOT NULL,
		version INTEGER NOT NULL,
		state TEXT NOT NULL,
		session_id TEXT,
		started TEXT NOT NULL,
		ended TEXT,
		error_code TEXT,
		error_text TEXT,
		counts TEXT,
		UNIQUE (routine_id, slot)
	)`,
}

// schemaV14 adds the stored proposals of the productivity area (plan 4.2, D-141, D-148): an Asks
// call made in a run, with its exact arguments and their hash. A row is executable only while it is
// pending, its hash and revision match what the owner approved, and it is not a rehearsal.
var schemaV14 = []string{
	`CREATE TABLE proposals (
		id TEXT PRIMARY KEY,
		group_id TEXT NOT NULL,
		run_id TEXT NOT NULL DEFAULT '',
		routine_id TEXT NOT NULL DEFAULT '',
		session_id TEXT NOT NULL DEFAULT '',
		server_id TEXT NOT NULL,
		tool_name TEXT NOT NULL,
		args_json TEXT NOT NULL,
		args_hash TEXT NOT NULL,
		original_args_json TEXT NOT NULL,
		revision INTEGER NOT NULL,
		summary TEXT NOT NULL DEFAULT '',
		source_ref TEXT NOT NULL DEFAULT '',
		tentative TEXT NOT NULL DEFAULT '',
		state TEXT NOT NULL CHECK (state IN ('pending', 'executing', 'executed', 'failed', 'unknown', 'discarded', 'expired')),
		rehearsal INTEGER NOT NULL DEFAULT 0,
		created TEXT NOT NULL,
		expires TEXT NOT NULL,
		decided_by TEXT NOT NULL DEFAULT '',
		decided_at TEXT,
		executed_at TEXT,
		result_code TEXT NOT NULL DEFAULT ''
	)`,
	`CREATE INDEX proposals_state ON proposals(state)`,
	`CREATE INDEX proposals_run ON proposals(run_id)`,
}

// schemaV5 adds a project's watcher skip list (D-065): a JSON array, NULL when none.
var schemaV5 = []string{
	`ALTER TABLE projects ADD COLUMN watch_skip TEXT`,
}

// schemaV6 adds the last usage_update of each session (C1, D-092): one row per session that has
// reported usage. Nothing is estimated; a session without a row has no usage.
var schemaV6 = []string{
	`CREATE TABLE session_usage (
		session_id TEXT PRIMARY KEY,
		used INTEGER NOT NULL,
		size INTEGER NOT NULL,
		cost_amount REAL,
		cost_currency TEXT,
		updated TEXT NOT NULL
	) WITHOUT ROWID`,
}

// schemaV8 adds the MCP servers each session enables (D-107): one row per enabled gateway server.
// A session with no rows has none. A row names a server id; a removed server is dropped when read.
var schemaV8 = []string{
	`CREATE TABLE session_mcp (
		session_id TEXT NOT NULL,
		server_id TEXT NOT NULL,
		PRIMARY KEY (session_id, server_id)
	) WITHOUT ROWID`,
}

// Store is one open database. It is safe for concurrent use.
type Store struct {
	db *sql.DB
}

// Event is one logged message for a session.
type Event struct {
	SessionID string
	Seq       int64
	TS        string
	Kind      string
	Message   string
}

// Open opens (and creates or migrates) the database at path.
func Open(path string) (*Store, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, err
	}
	q := url.Values{}
	for _, p := range []string{"journal_mode(WAL)", "synchronous(NORMAL)", "busy_timeout(5000)", "foreign_keys(ON)"} {
		q.Add("_pragma", p)
	}
	q.Set("_txlock", "immediate")
	db, err := sql.Open("sqlite", "file:"+path+"?"+q.Encode())
	if err != nil {
		return nil, err
	}
	// One connection: writes are serialized in the gateway, so SQLite never returns SQLITE_BUSY
	// between two of its own connections, and seq assignment cannot race.
	db.SetMaxOpenConns(1)
	s := &Store{db: db}
	if err := s.migrate(); err != nil {
		db.Close()
		return nil, err
	}
	return s, nil
}

func (s *Store) Close() error { return s.db.Close() }

func (s *Store) migrate() error {
	var version int
	if err := s.db.QueryRow(`PRAGMA user_version`).Scan(&version); err != nil {
		return err
	}
	switch {
	case version == SchemaVersion:
		return nil
	case version > SchemaVersion:
		return fmt.Errorf("database schema %d is newer than this gateway (%d)", version, SchemaVersion)
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	steps := []struct {
		version int
		stmts   []string
	}{{1, schemaV1}, {2, schemaV2}, {3, schemaV3}, {4, schemaV4}, {5, schemaV5}, {6, schemaV6}, {7, schemaV7}, {8, schemaV8}, {9, schemaV9}, {10, schemaV10}, {11, schemaV11}, {12, schemaV12}, {13, schemaV13}, {14, schemaV14}, {15, schemaV15}, {16, schemaV16}, {17, schemaV17}, {18, schemaV18}, {19, schemaV19}, {20, schemaV20}, {21, schemaV21}, {22, schemaV22}, {23, schemaV23}, {24, schemaV24}, {25, schemaV25}, {27, schemaV27}}
	for _, step := range steps {
		if version >= step.version {
			continue
		}
		for _, stmt := range step.stmts {
			if _, err := tx.Exec(stmt); err != nil {
				return err
			}
		}
	}
	if _, err := tx.Exec(fmt.Sprintf(`PRAGMA user_version = %d`, SchemaVersion)); err != nil {
		return err
	}
	return tx.Commit()
}

// JournalMode returns SQLite's journal mode (for checks).
func (s *Store) JournalMode() (string, error) {
	var mode string
	err := s.db.QueryRow(`PRAGMA journal_mode`).Scan(&mode)
	return mode, err
}

// AppendEvent logs one message for a session and returns its seq: 1 for the first event of a
// session, then one more than the last (FR-18). The event is committed when this returns.
func (s *Store) AppendEvent(ctx context.Context, sessionID, kind string, message []byte) (int64, error) {
	if sessionID == "" {
		return 0, errors.New("empty session id")
	}
	var seq int64
	err := s.db.QueryRowContext(ctx, `
		INSERT INTO events (session_id, seq, ts, kind, message)
		SELECT ?1, COALESCE(MAX(seq), 0) + 1, ?2, ?3, ?4 FROM events WHERE session_id = ?1
		RETURNING seq`,
		sessionID, time.Now().UTC().Format("2006-01-02T15:04:05.000Z"), kind, string(message)).Scan(&seq)
	return seq, err
}

// HeadSeq is the last seq of a session, or 0 when it has no events.
func (s *Store) HeadSeq(ctx context.Context, sessionID string) (int64, error) {
	var seq int64
	err := s.db.QueryRowContext(ctx, `SELECT COALESCE(MAX(seq), 0) FROM events WHERE session_id = ?`, sessionID).Scan(&seq)
	return seq, err
}

// EventsAfter calls fn for each event of a session with seq > afterSeq, in seq order, up to
// upToSeq when it is above 0. It stops at the first error from fn.
func (s *Store) EventsAfter(ctx context.Context, sessionID string, afterSeq, upToSeq int64, fn func(Event) error) error {
	if upToSeq <= 0 {
		upToSeq = 1<<62 - 1
	}
	rows, err := s.db.QueryContext(ctx,
		`SELECT seq, ts, kind, message FROM events WHERE session_id = ? AND seq > ? AND seq <= ? ORDER BY seq`,
		sessionID, afterSeq, upToSeq)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		e := Event{SessionID: sessionID}
		if err := rows.Scan(&e.Seq, &e.TS, &e.Kind, &e.Message); err != nil {
			return err
		}
		if err := fn(e); err != nil {
			return err
		}
	}
	return rows.Err()
}

// Project is one registered project (FR-17).
type Project struct {
	ID          string
	Name        string
	Path        string // realpath on the gateway host
	DefaultMode string // "" when unset
	Created     string
	DenyPaths   []string // additions to the secret deny-list (D-050); the built-ins always apply
	WatchSkip   []string // folders the git watcher adds to its skip list (D-065)
	// Runner is the id of the agent this project runs by default, from the gateway config's
	// runners. A session may name another runner (SessionRunner). "" only before the startup
	// backfill (AssignUnsetRunners).
	Runner string
	// ParentID is the project a worktree project was made from, "" for an ordinary project (D-125).
	ParentID string
	// Branch is the git branch of a worktree project, "" for an ordinary project (D-125).
	Branch string
	// Secondary is set only on the copy of a project the supervisor hands the runner for an agent
	// that is not the project's own runner (D-125). It is never stored. It makes container, lock and
	// file names carry the runner, so the project's own agent keeps the names it always had.
	Secondary bool
	// AutoApprove makes the gateway answer this project's permission requests with an allow
	// option instead of asking the phone (D-124). Off by default.
	AutoApprove bool
	// Kind is KindProductivity for the one workspace of the productivity area (plan 4.2). "" is a
	// project of code: the column is NULL for it, and it is read back as "".
	Kind string
}

// ErrDuplicatePath means a project with the same path is already registered.
var ErrDuplicatePath = errors.New("a project with this path is already registered")

// CreateProject inserts a project. It returns ErrDuplicatePath when the path is taken.
func (s *Store) CreateProject(ctx context.Context, p Project) error {
	var mode any
	if p.DefaultMode != "" {
		mode = p.DefaultMode
	}
	deny, err := encodeList(p.DenyPaths)
	if err != nil {
		return err
	}
	skip, err := encodeList(p.WatchSkip)
	if err != nil {
		return err
	}
	var parent, branch any
	if p.ParentID != "" {
		parent = p.ParentID
	}
	if p.Branch != "" {
		branch = p.Branch
	}
	var kind any
	switch p.Kind {
	case "", KindCode:
		// NULL is code, so every project made before schema 13 reads the same as a new one.
	case KindProductivity:
		kind = KindProductivity
	default:
		return fmt.Errorf("project kind %q is not one of code, productivity", p.Kind)
	}
	_, err = s.db.ExecContext(ctx,
		`INSERT INTO projects (id, name, path, default_mode, created, deny_paths, watch_skip, runner, parent_id, branch, kind) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		p.ID, p.Name, p.Path, mode, p.Created, deny, skip, p.Runner, parent, branch, kind)
	if err != nil && strings.Contains(err.Error(), "UNIQUE constraint failed: projects.path") {
		return ErrDuplicatePath
	}
	// The partial index on kind reports the column, not its name.
	if err != nil && strings.Contains(err.Error(), "UNIQUE constraint failed: projects.kind") {
		return ErrWorkspaceExists
	}
	return err
}

// SetAutoApprove turns a project's auto-approve switch on or off (D-124). It returns the project as
// stored, or nil when no project has this id.
func (s *Store) SetAutoApprove(ctx context.Context, id string, on bool) (*Project, error) {
	v := 0
	if on {
		v = 1
	}
	res, err := s.db.ExecContext(ctx, `UPDATE projects SET auto_approve = ? WHERE id = ?`, v, id)
	if err != nil {
		return nil, err
	}
	if n, err := res.RowsAffected(); err != nil || n == 0 {
		return nil, err
	}
	return s.ProjectByID(ctx, id)
}

// AssignUnsetRunners gives every project with no runner the id runner, once. The gateway calls it
// at start with its configured default, so projects made before multi-runner keep the agent they
// were made with. It returns how many projects it changed.
func (s *Store) AssignUnsetRunners(ctx context.Context, runner string) (int64, error) {
	res, err := s.db.ExecContext(ctx, `UPDATE projects SET runner = ? WHERE runner IS NULL OR runner = ''`, runner)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

// projectColumns is the SELECT list of every project read, in the order scanProject reads it.
const projectColumns = `id, name, path, COALESCE(default_mode, ''), created, COALESCE(deny_paths, ''), COALESCE(watch_skip, ''), COALESCE(runner, ''), COALESCE(auto_approve, 0), COALESCE(parent_id, ''), COALESCE(branch, ''), COALESCE(kind, '')`

// scanProject reads one row of projectColumns.
func scanProject(row interface{ Scan(...any) error }) (Project, error) {
	var p Project
	var deny, skip string
	var auto int
	if err := row.Scan(&p.ID, &p.Name, &p.Path, &p.DefaultMode, &p.Created, &deny, &skip, &p.Runner, &auto, &p.ParentID, &p.Branch, &p.Kind); err != nil {
		return Project{}, err
	}
	p.AutoApprove = auto == 1
	var err error
	if p.DenyPaths, err = parseList("stored denyPaths", deny); err != nil {
		return Project{}, err
	}
	if p.WatchSkip, err = parseList("stored watchSkip", skip); err != nil {
		return Project{}, err
	}
	return p, nil
}

// Projects lists every project, oldest first.
func (s *Store) Projects(ctx context.Context) ([]Project, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+projectColumns+` FROM projects ORDER BY created, id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Project{}
	for rows.Next() {
		p, err := scanProject(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// ProjectByPath returns the project registered at path, or nil.
func (s *Store) ProjectByPath(ctx context.Context, path string) (*Project, error) {
	return s.projectWhere(ctx, s.db, `path = ?`, path)
}

// ProjectByID returns the project with this id, or nil.
func (s *Store) ProjectByID(ctx context.Context, id string) (*Project, error) {
	return s.projectWhere(ctx, s.db, `id = ?`, id)
}

// queryer is the read part shared by *sql.DB and *sql.Tx.
type queryer interface {
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

func (s *Store) projectWhere(ctx context.Context, q queryer, where string, arg any) (*Project, error) {
	p, err := scanProject(q.QueryRowContext(ctx, `SELECT `+projectColumns+` FROM projects WHERE `+where, arg))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &p, nil
}

// UpdateProjectLists applies fn to a project's stored lists (D-066, D-067) in one transaction, so
// two updates cannot lose each other's entries. fn may change DenyPaths and WatchSkip and must not
// use the database. If fn returns an error nothing is written and that error is returned. It
// returns the project as stored, or nil when no project has this id.
func (s *Store) UpdateProjectLists(ctx context.Context, id string, fn func(p *Project) error) (*Project, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	p, err := s.projectWhere(ctx, tx, `id = ?`, id)
	if err != nil || p == nil {
		return nil, err
	}
	if err := fn(p); err != nil {
		return nil, err
	}
	deny, err := encodeList(p.DenyPaths)
	if err != nil {
		return nil, err
	}
	skip, err := encodeList(p.WatchSkip)
	if err != nil {
		return nil, err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE projects SET deny_paths = ?, watch_skip = ? WHERE id = ?`, deny, skip, id); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return p, nil
}

// encodeList stores a list as a JSON array, or NULL when it is empty.
func encodeList(list []string) (any, error) {
	if len(list) == 0 {
		return nil, nil
	}
	b, err := json.Marshal(list)
	if err != nil {
		return nil, err
	}
	return string(b), nil
}

// RecordSession notes that a session belongs to a project. A new session starts "idle"; an
// existing one keeps its status and gets a new last activity. It returns an error if the session
// is already recorded for another project.
func (s *Store) RecordSession(ctx context.Context, sessionID, projectID string) error {
	now := time.Now().UTC().Format("2006-01-02T15:04:05.000Z")
	res, err := s.db.ExecContext(ctx, `
		INSERT INTO sessions (session_id, project_id, status, last_activity, created) VALUES (?1, ?2, 'idle', ?3, ?3)
		ON CONFLICT (session_id) DO UPDATE SET last_activity = ?3 WHERE project_id = ?2`,
		sessionID, projectID, now)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrSessionElsewhere
	}
	return nil
}

// ErrSessionElsewhere means the session is recorded for another project.
var ErrSessionElsewhere = errors.New("the session belongs to another project")

// SessionProject returns the project id of a recorded session, or "".
func (s *Store) SessionProject(ctx context.Context, sessionID string) (string, error) {
	var id string
	err := s.db.QueryRowContext(ctx, `SELECT project_id FROM sessions WHERE session_id = ?`, sessionID).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return id, err
}

// SetSessionRunner records the runner a session runs on (D-125). The id must be one of the
// gateway's runners; the caller checks that.
func (s *Store) SetSessionRunner(ctx context.Context, sessionID, runner string) error {
	_, err := s.db.ExecContext(ctx, `UPDATE sessions SET runner = ? WHERE session_id = ?`, runner, sessionID)
	return err
}

// SessionRunner returns the runner recorded for a session, or "" when none is recorded: the
// session runs on its project's runner (D-125).
func (s *Store) SessionRunner(ctx context.Context, sessionID string) (string, error) {
	var r sql.NullString
	err := s.db.QueryRowContext(ctx, `SELECT runner FROM sessions WHERE session_id = ?`, sessionID).Scan(&r)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return r.String, err
}

// SetSessionAutoApprove records a session's auto-approve setting (D-124 amended). A nil v clears
// it back to inherit, so the session follows its project's switch again. The caller checks that
// the session exists.
func (s *Store) SetSessionAutoApprove(ctx context.Context, sessionID string, v *bool) error {
	var val sql.NullInt64
	if v != nil {
		val = sql.NullInt64{Valid: true, Int64: 0}
		if *v {
			val.Int64 = 1
		}
	}
	_, err := s.db.ExecContext(ctx, `UPDATE sessions SET auto_approve = ? WHERE session_id = ?`, val, sessionID)
	return err
}

// SessionAutoApprove returns a session's auto-approve setting: nil when it inherits the project's
// switch (NULL), including when the session has no row. Any read error is returned to the caller,
// which must then ask the phone.
func (s *Store) SessionAutoApprove(ctx context.Context, sessionID string) (*bool, error) {
	var v sql.NullInt64
	err := s.db.QueryRowContext(ctx, `SELECT auto_approve FROM sessions WHERE session_id = ?`, sessionID).Scan(&v)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if !v.Valid {
		return nil, nil
	}
	on := v.Int64 == 1
	return &on, nil
}

// SetSessionTitle records the title the agent gave a session.
func (s *Store) SetSessionTitle(ctx context.Context, sessionID, title string) error {
	_, err := s.db.ExecContext(ctx, `UPDATE sessions SET title = ? WHERE session_id = ?`, title, sessionID)
	return err
}

// SetSessionTitleIfEmpty records a provisional title taken from the first prompt. It changes nothing
// when the session already has a title, so the agent's own title is never overwritten by it.
func (s *Store) SetSessionTitleIfEmpty(ctx context.Context, sessionID, title string) error {
	_, err := s.db.ExecContext(ctx,
		`UPDATE sessions SET title = ? WHERE session_id = ? AND (title IS NULL OR title = '')`, title, sessionID)
	return err
}

// SetSessionStatus records how a session's last turn ended: "idle" or "error".
func (s *Store) SetSessionStatus(ctx context.Context, sessionID, status string) error {
	_, err := s.db.ExecContext(ctx, `UPDATE sessions SET status = ? WHERE session_id = ?`, status, sessionID)
	return err
}

// DeleteSession removes a session, its events and its read markers.
func (s *Store) DeleteSession(ctx context.Context, sessionID string) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := deleteSessionRows(ctx, tx, sessionID); err != nil {
		return err
	}
	return tx.Commit()
}

// deleteSessionRows removes every row of one session.
func deleteSessionRows(ctx context.Context, tx *sql.Tx, sessionID string) error {
	for _, q := range []string{
		`DELETE FROM events WHERE session_id = ?`,
		`DELETE FROM reads WHERE session_id = ?`,
		`DELETE FROM snapshots WHERE session_id = ?`,
		`DELETE FROM session_usage WHERE session_id = ?`,
		`DELETE FROM session_mcp WHERE session_id = ?`,
		`DELETE FROM ask_sessions WHERE session_id = ?`,
		`DELETE FROM sessions WHERE session_id = ?`,
	} {
		if _, err := tx.ExecContext(ctx, q, sessionID); err != nil {
			return err
		}
	}
	return nil
}

// SessionRow is one session in the index (FR-21).
type SessionRow struct {
	SessionID    string
	ProjectID    string
	Title        *string
	Status       string // stored: "idle" or "error"
	LastActivity string
	HeadSeq      int64
	Unread       int64
	Usage        *Usage // nil when the agent has reported none (C1)
}

// Usage is the last usage_update the agent sent for a session (C1, D-092). Cost is nil when the
// agent's last update carried none. Updated is when the gateway stored it (RFC 3339, UTC).
type Usage struct {
	Used, Size   int64
	CostAmount   *float64
	CostCurrency *string
	Updated      string
}

// SetUsage replaces a session's usage with u and stamps the time. It writes only for a recorded
// session: a usage update for a session the gateway does not know is dropped.
func (s *Store) SetUsage(ctx context.Context, sessionID string, u Usage) error {
	var amount, currency any
	if u.CostAmount != nil {
		amount = *u.CostAmount
	}
	if u.CostCurrency != nil {
		currency = *u.CostCurrency
	}
	now := time.Now().UTC().Format("2006-01-02T15:04:05.000Z")
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO session_usage (session_id, used, size, cost_amount, cost_currency, updated)
		SELECT ?1, ?2, ?3, ?4, ?5, ?6 FROM sessions WHERE session_id = ?1
		ON CONFLICT (session_id) DO UPDATE SET used = excluded.used, size = excluded.size,
			cost_amount = excluded.cost_amount, cost_currency = excluded.cost_currency, updated = excluded.updated`,
		sessionID, u.Used, u.Size, amount, currency, now)
	return err
}

// SessionIndex lists the recorded sessions, newest activity first, for one project or (projectID
// "") all. Unread counts the turns that ended after the identity's read marker. Last activity is
// the time of the last event, or of the last record when that is later.
func (s *Store) SessionIndex(ctx context.Context, identity, projectID string) ([]SessionRow, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT s.session_id, s.project_id, s.title, s.status,
		       MAX(s.last_activity, COALESCE((SELECT ts FROM events e WHERE e.session_id = s.session_id ORDER BY seq DESC LIMIT 1), '')) AS activity,
		       COALESCE((SELECT MAX(seq) FROM events e WHERE e.session_id = s.session_id), 0),
		       (SELECT COUNT(*) FROM events e WHERE e.session_id = s.session_id AND e.kind = 'turn_ended'
		          AND e.seq > COALESCE((SELECT last_seen_seq FROM reads r WHERE r.identity = ?1 AND r.session_id = s.session_id), 0)),
		       u.used, u.size, u.cost_amount, u.cost_currency, u.updated
		FROM sessions s
		LEFT JOIN session_usage u ON u.session_id = s.session_id
		WHERE ?2 = '' OR s.project_id = ?2
		ORDER BY activity DESC, s.session_id`, identity, projectID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []SessionRow{}
	for rows.Next() {
		var r SessionRow
		var title, currency, updated sql.NullString
		var used, size sql.NullInt64
		var amount sql.NullFloat64
		if err := rows.Scan(&r.SessionID, &r.ProjectID, &title, &r.Status, &r.LastActivity, &r.HeadSeq, &r.Unread,
			&used, &size, &amount, &currency, &updated); err != nil {
			return nil, err
		}
		if title.Valid {
			t := title.String
			r.Title = &t
		}
		if used.Valid && size.Valid && updated.Valid {
			u := &Usage{Used: used.Int64, Size: size.Int64, Updated: updated.String}
			if amount.Valid {
				a := amount.Float64
				u.CostAmount = &a
			}
			if currency.Valid {
				c := currency.String
				u.CostCurrency = &c
			}
			r.Usage = u
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// MarkRead moves an identity's read marker for a session forward to seq, capped at the session's
// head. It never moves back. It returns the marker after the change.
func (s *Store) MarkRead(ctx context.Context, identity, sessionID string, seq int64) (int64, error) {
	var marker int64
	err := s.db.QueryRowContext(ctx, `
		INSERT INTO reads (identity, session_id, last_seen_seq)
		VALUES (?1, ?2, MIN(?3, (SELECT COALESCE(MAX(seq), 0) FROM events WHERE session_id = ?2)))
		ON CONFLICT (identity, session_id) DO UPDATE SET last_seen_seq = MAX(last_seen_seq, excluded.last_seen_seq)
		RETURNING last_seen_seq`, identity, sessionID, seq).Scan(&marker)
	return marker, err
}

// Approval is one permission request the gateway relayed (FR-22, D-031).
type Approval struct {
	ID, SessionID, AgentRequestID, ToolCall, Options, Since string
	AnsweredBy, Outcome                                     string // "" while open
}

// InsertApproval records an open approval.
func (s *Store) InsertApproval(ctx context.Context, a Approval) error {
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO approvals (id, session_id, agent_request_id, tool_call, options, since) VALUES (?, ?, ?, ?, ?, ?)`,
		a.ID, a.SessionID, a.AgentRequestID, a.ToolCall, a.Options, a.Since)
	return err
}

// AnswerApproval records who or what closed an open approval, and the outcome sent to the agent.
func (s *Store) AnswerApproval(ctx context.Context, id, answeredBy, outcome string) error {
	_, err := s.db.ExecContext(ctx,
		`UPDATE approvals SET answered_by = ?, outcome = ? WHERE id = ? AND answered_by IS NULL`, answeredBy, outcome, id)
	return err
}

// ApprovalByID returns an approval, or nil.
func (s *Store) ApprovalByID(ctx context.Context, id string) (*Approval, error) {
	var a Approval
	err := s.db.QueryRowContext(ctx, `
		SELECT id, session_id, agent_request_id, tool_call, options, since, COALESCE(answered_by, ''), COALESCE(outcome, '')
		FROM approvals WHERE id = ?`, id).
		Scan(&a.ID, &a.SessionID, &a.AgentRequestID, &a.ToolCall, &a.Options, &a.Since, &a.AnsweredBy, &a.Outcome)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &a, nil
}

// CloseOpenApprovals marks every open approval as closed by reason. A gateway that starts has no
// agent, so no approval from before can still be answered.
func (s *Store) CloseOpenApprovals(ctx context.Context, reason string) (int64, error) {
	res, err := s.db.ExecContext(ctx, `UPDATE approvals SET answered_by = ?, outcome = '' WHERE answered_by IS NULL`, reason)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

// MaxApprovalSeq is the highest n in an approval id "acpcode-perm-<n>", or 0, so ids stay unique
// across gateway restarts.
func (s *Store) MaxApprovalSeq(ctx context.Context) (int64, error) {
	var n int64
	err := s.db.QueryRowContext(ctx,
		`SELECT COALESCE(MAX(CAST(SUBSTR(id, 14) AS INTEGER)), 0) FROM approvals WHERE id LIKE 'acpcode-perm-%'`).Scan(&n)
	return n, err
}

// TurnCount is the number of turns logged for a session: the number of its turn_started events.
func (s *Store) TurnCount(ctx context.Context, sessionID string) (int64, error) {
	var n int64
	err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM events WHERE session_id = ? AND kind = 'turn_started'`, sessionID).Scan(&n)
	return n, err
}

// SetStartTree and SetEndTree record the git tree of the project at a turn's start and end (D-036).
func (s *Store) SetStartTree(ctx context.Context, sessionID string, turn int64, tree string) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO snapshots (session_id, turn, start_tree) VALUES (?, ?, ?)
		ON CONFLICT (session_id, turn) DO UPDATE SET start_tree = excluded.start_tree`, sessionID, turn, tree)
	return err
}

func (s *Store) SetEndTree(ctx context.Context, sessionID string, turn int64, tree string) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO snapshots (session_id, turn, end_tree) VALUES (?, ?, ?)
		ON CONFLICT (session_id, turn) DO UPDATE SET end_tree = excluded.end_tree`, sessionID, turn, tree)
	return err
}

// Snapshot returns a turn's trees; empty strings when one was not taken. found is false when the
// turn has no row.
func (s *Store) Snapshot(ctx context.Context, sessionID string, turn int64) (start, end string, found bool, err error) {
	var a, b sql.NullString
	err = s.db.QueryRowContext(ctx, `SELECT start_tree, end_tree FROM snapshots WHERE session_id = ? AND turn = ?`, sessionID, turn).Scan(&a, &b)
	if errors.Is(err, sql.ErrNoRows) {
		return "", "", false, nil
	}
	return a.String, b.String, err == nil, err
}

// parseList reads a stored JSON array ("" when none).
func parseList(what, v string) ([]string, error) {
	if v == "" {
		return nil, nil
	}
	var out []string
	if err := json.Unmarshal([]byte(v), &out); err != nil {
		return nil, fmt.Errorf("%s: %w", what, err)
	}
	return out, nil
}

// PushToken is a device's APNs token (D-052).
type PushToken struct {
	Identity, Device, Token, Environment, Updated string
}

// SetPushToken stores a device's token, replacing any earlier one for the same identity and device.
func (s *Store) SetPushToken(ctx context.Context, t PushToken) error {
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO push_tokens (identity, device, token, environment, updated) VALUES (?, ?, ?, ?, ?)
		ON CONFLICT (identity, device) DO UPDATE SET token = excluded.token, environment = excluded.environment, updated = excluded.updated`,
		t.Identity, t.Device, t.Token, t.Environment, t.Updated)
	return err
}

// DeletePushToken removes a device's token and reports whether there was one.
func (s *Store) DeletePushToken(ctx context.Context, identity, device string) (bool, error) {
	res, err := s.db.ExecContext(ctx, `DELETE FROM push_tokens WHERE identity = ? AND device = ?`, identity, device)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n > 0, err
}

// DeletePushTokenIfEqual removes a device's token only while it still holds `token`, so a token
// that APNs rejected cannot remove a newer one the device registered meanwhile (D-053).
func (s *Store) DeletePushTokenIfEqual(ctx context.Context, identity, device, token string) (bool, error) {
	res, err := s.db.ExecContext(ctx, `DELETE FROM push_tokens WHERE identity = ? AND device = ? AND token = ?`, identity, device, token)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n > 0, err
}

// AllPushTokens lists every stored token, for delivery (D-053). Every device of this gateway's
// owner shares the projects, so every token is a target (FR-25).
func (s *Store) AllPushTokens(ctx context.Context) ([]PushToken, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT identity, device, token, environment, updated FROM push_tokens ORDER BY identity, device`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []PushToken
	for rows.Next() {
		var t PushToken
		if err := rows.Scan(&t.Identity, &t.Device, &t.Token, &t.Environment, &t.Updated); err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// PushTokens lists the tokens of an identity (delivery, 3.11, reads this).
func (s *Store) PushTokens(ctx context.Context, identity string) ([]PushToken, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT identity, device, token, environment, updated FROM push_tokens WHERE identity = ? ORDER BY device`, identity)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []PushToken
	for rows.Next() {
		var t PushToken
		if err := rows.Scan(&t.Identity, &t.Device, &t.Token, &t.Environment, &t.Updated); err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// SessionActivity is one recorded session with the time of its last use: the later of its record
// and its last event (the same rule as the sessions index). Used by the event retention sweep.
type SessionActivity struct {
	SessionID string
	ProjectID string
	Kind      string // the project's kind, "" for a code project
	Activity  string // RFC 3339, "" when unknown
}

// SessionActivities lists every recorded session with its last activity and project kind.
func (s *Store) SessionActivities(ctx context.Context) ([]SessionActivity, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT s.session_id, s.project_id, COALESCE(p.kind, ''),
		       MAX(s.last_activity, COALESCE((SELECT ts FROM events e WHERE e.session_id = s.session_id ORDER BY seq DESC LIMIT 1), ''))
		FROM sessions s LEFT JOIN projects p ON p.id = s.project_id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []SessionActivity
	for rows.Next() {
		var a SessionActivity
		if err := rows.Scan(&a.SessionID, &a.ProjectID, &a.Kind, &a.Activity); err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}
