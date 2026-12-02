package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"

	_ "modernc.org/sqlite" // database/sql driver
)

const (
	dsnParams     = "?_txlock=immediate&_pragma=busy_timeout(30000)&_pragma=journal_mode(WAL)&_pragma=synchronous(NORMAL)"
	schemaVersion = "1"
	schema        = `
CREATE TABLE meta  (key TEXT PRIMARY KEY, value TEXT);
CREATE TABLE items (
  identifier    TEXT PRIMARY KEY,
  uuid          TEXT UNIQUE NOT NULL,
  seen          TEXT NOT NULL,
  wrote         TEXT,
  local_hash    TEXT NOT NULL,
  base          TEXT NOT NULL,
  conflict_seen TEXT
);
CREATE TABLE names (
  kind TEXT NOT NULL,
  uuid TEXT NOT NULL,
  name TEXT NOT NULL,
  PRIMARY KEY (kind, uuid)
);`
)

// Row is one item's sync bookkeeping. Empty Wrote and ConflictSeen are NULL.
type Row struct {
	Identifier   string
	UUID         string
	Seen         string
	Wrote        string
	LocalHash    string
	Base         string
	ConflictSeen string
}

// DB is meta.db.
type DB struct{ sql *sql.DB }

func dbPath(root string) string { return filepath.Join(root, Dir, "meta.db") }

func open(path string) (*sql.DB, error) {
	u := url.URL{Scheme: "file", Path: path}
	return sql.Open("sqlite", u.String()+dsnParams)
}

// CreateDB makes a new empty meta.db.
func CreateDB(ctx context.Context, root string) error {
	db, err := open(dbPath(root))
	if err != nil {
		return err
	}
	defer db.Close()
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("creating meta.db: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, schema); err != nil {
		return fmt.Errorf("creating meta.db: %w", err)
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO meta (key, value) VALUES ('schema_version', ?)`, schemaVersion); err != nil {
		return fmt.Errorf("creating meta.db: %w", err)
	}
	return tx.Commit()
}

// OpenDB opens an existing meta.db.
func OpenDB(ctx context.Context, root string) (*DB, error) {
	path := dbPath(root)
	if _, err := os.Stat(path); errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("%s is missing", path)
	}
	db, err := open(path)
	if err != nil {
		return nil, err
	}
	var version string
	if err := db.QueryRowContext(ctx, `SELECT value FROM meta WHERE key = 'schema_version'`).Scan(&version); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("reading meta.db: %w", err)
	}
	if version != schemaVersion {
		_ = db.Close()
		return nil, fmt.Errorf("meta.db has schema version %s; this build understands %s", version, schemaVersion)
	}
	return &DB{db}, nil
}

// Close closes the database.
func (d *DB) Close() error { return d.sql.Close() }

// Rows returns every item row, keyed by identifier.
func (d *DB) Rows(ctx context.Context) (map[string]*Row, error) {
	rows, err := d.sql.QueryContext(ctx,
		`SELECT identifier, uuid, seen, COALESCE(wrote, ''), local_hash, base, COALESCE(conflict_seen, '') FROM items`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]*Row{}
	for rows.Next() {
		r := &Row{}
		if err := rows.Scan(&r.Identifier, &r.UUID, &r.Seen, &r.Wrote, &r.LocalHash, &r.Base, &r.ConflictSeen); err != nil {
			return nil, err
		}
		out[r.Identifier] = r
	}
	return out, rows.Err()
}

// Put inserts or replaces one item's row in a single transaction. It runs
// even if ctx has been cancelled, since it records work already done.
func (d *DB) Put(ctx context.Context, r *Row) error {
	_, err := d.sql.ExecContext(context.WithoutCancel(ctx), `
INSERT OR REPLACE INTO items (identifier, uuid, seen, wrote, local_hash, base, conflict_seen)
VALUES (?, ?, ?, NULLIF(?, ''), ?, ?, NULLIF(?, ''))`,
		r.Identifier, r.UUID, r.Seen, r.Wrote, r.LocalHash, r.Base, r.ConflictSeen)
	if err != nil {
		return fmt.Errorf("saving %s in meta.db: %w", r.Identifier, err)
	}
	return nil
}

// Delete drops one item's row.
func (d *DB) Delete(ctx context.Context, identifier string) error {
	_, err := d.sql.ExecContext(context.WithoutCancel(ctx), `DELETE FROM items WHERE identifier = ?`, identifier)
	return err
}

// Names returns uuid -> name for one kind.
func (d *DB) Names(ctx context.Context, kind string) (map[string]string, error) {
	rows, err := d.sql.QueryContext(ctx, `SELECT uuid, name FROM names WHERE kind = ?`, kind)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]string{}
	for rows.Next() {
		var uuid, name string
		if err := rows.Scan(&uuid, &name); err != nil {
			return nil, err
		}
		out[uuid] = name
	}
	return out, rows.Err()
}

// SaveNames stores uuid -> name entries of one kind. With replace, entries
// not in names are dropped; without, they are kept.
func (d *DB) SaveNames(ctx context.Context, kind string, names map[string]string, replace bool) error {
	tx, err := d.sql.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if replace {
		if _, err := tx.ExecContext(ctx, `DELETE FROM names WHERE kind = ?`, kind); err != nil {
			return err
		}
	}
	stmt, err := tx.PrepareContext(ctx, `INSERT OR REPLACE INTO names (kind, uuid, name) VALUES (?, ?, ?)`)
	if err != nil {
		return err
	}
	defer stmt.Close()
	for uuid, name := range names {
		if _, err := stmt.ExecContext(ctx, kind, uuid, name); err != nil {
			return err
		}
	}
	return tx.Commit()
}
