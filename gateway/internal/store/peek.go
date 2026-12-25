package store

import (
	"database/sql"
	"errors"
	"net/url"
	"os"
	"strings"
)

// PeekProject is what the productivity setup reads from a project row (D-172): enough to know
// the stored workspace and where projects are. Kind and Runner are "" when the row has none.
type PeekProject struct {
	ID, Path, Kind, Runner string
}

// PeekProjects reads the projects of an existing database WITHOUT migrating or creating it. A
// missing file gives no projects. An old schema with no kind or runner column is read as having
// neither. The file is opened read-only.
func PeekProjects(path string) ([]PeekProject, error) {
	if _, err := os.Stat(path); errors.Is(err, os.ErrNotExist) {
		return nil, nil
	} else if err != nil {
		return nil, err
	}
	q := url.Values{}
	q.Set("mode", "ro")
	db, err := sql.Open("sqlite", "file:"+path+"?"+q.Encode())
	if err != nil {
		return nil, err
	}
	defer db.Close()
	db.SetMaxOpenConns(1)

	cols, err := peekColumns(db)
	if err != nil {
		return nil, err
	}
	if !cols["id"] || !cols["path"] {
		return nil, nil // no projects table
	}
	kind, runner := "NULL", "NULL"
	if cols["kind"] {
		kind = "kind"
	}
	if cols["runner"] {
		runner = "runner"
	}
	rows, err := db.Query(`SELECT id, path, ` + kind + `, ` + runner + ` FROM projects ORDER BY created, id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []PeekProject
	for rows.Next() {
		var p PeekProject
		var k, r sql.NullString
		if err := rows.Scan(&p.ID, &p.Path, &k, &r); err != nil {
			return nil, err
		}
		p.Kind, p.Runner = k.String, r.String
		out = append(out, p)
	}
	return out, rows.Err()
}

// peekColumns lists the columns of the projects table. A missing table gives an empty set.
func peekColumns(db *sql.DB) (map[string]bool, error) {
	rows, err := db.Query(`PRAGMA table_info(projects)`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	cols := map[string]bool{}
	for rows.Next() {
		var cid, notnull, pk int
		var name, typ string
		var dflt sql.NullString
		if err := rows.Scan(&cid, &name, &typ, &notnull, &dflt, &pk); err != nil {
			return nil, err
		}
		cols[strings.ToLower(name)] = true
	}
	return cols, rows.Err()
}
