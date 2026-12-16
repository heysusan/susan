// Package sqlite is the driven adapter that keeps the items, the requests and the state files of the projects context in one
// SQLite file on a volume. It needs no server and no cgo.
package sqlite

import (
	"database/sql"
	"errors"
	"fmt"

	"github.com/gplanchat/susan/internal/projects/application"
	_ "modernc.org/sqlite" // registers the "sqlite" driver
)

// migrations run in order; the number of applied ones lives in PRAGMA user_version.
var migrations = []string{
	`CREATE TABLE items (
		id TEXT PRIMARY KEY, type TEXT NOT NULL, title TEXT NOT NULL, description TEXT NOT NULL, priority TEXT NOT NULL,
		parent TEXT NOT NULL, change TEXT NOT NULL, creator_kind TEXT NOT NULL, creator_name TEXT NOT NULL,
		external_ref TEXT NOT NULL
	);
	CREATE INDEX items_parent ON items(parent);
	CREATE TABLE item_blockers (
		item_id TEXT NOT NULL REFERENCES items(id) ON DELETE CASCADE, position INTEGER NOT NULL, blocker_id TEXT NOT NULL,
		PRIMARY KEY (item_id, position)
	);
	CREATE TABLE requests (
		id TEXT PRIMARY KEY, item TEXT NOT NULL, run TEXT NOT NULL, question_id TEXT NOT NULL, kind TEXT NOT NULL,
		question TEXT NOT NULL, options TEXT NOT NULL, resume_step TEXT NOT NULL, deadline TEXT NOT NULL,
		state TEXT NOT NULL, response TEXT NOT NULL,
		UNIQUE (run, question_id)
	);
	CREATE INDEX requests_item ON requests(item);
	CREATE TABLE states (run TEXT PRIMARY KEY, data BLOB NOT NULL, expires_at TEXT);`,
	`ALTER TABLE requests ADD COLUMN sequence INTEGER NOT NULL DEFAULT 1;
	ALTER TABLE requests ADD COLUMN recommended TEXT NOT NULL DEFAULT '';`,
	`CREATE TABLE confirmations (item_id TEXT PRIMARY KEY, by_kind TEXT NOT NULL, by_name TEXT NOT NULL, at TEXT NOT NULL);`,
	`CREATE TABLE run_links (seq INTEGER PRIMARY KEY AUTOINCREMENT, run TEXT NOT NULL UNIQUE, item TEXT NOT NULL, root TEXT NOT NULL);
	CREATE INDEX run_links_item ON run_links(item);
	CREATE INDEX run_links_root ON run_links(root);`,
	`ALTER TABLE items ADD COLUMN project TEXT NOT NULL DEFAULT '';`,
	`ALTER TABLE run_links ADD COLUMN kind TEXT NOT NULL DEFAULT '';`,
	`ALTER TABLE items ADD COLUMN closed_at TEXT NOT NULL DEFAULT '';
	ALTER TABLE items ADD COLUMN close_reason TEXT NOT NULL DEFAULT '';`,
	`ALTER TABLE items ADD COLUMN milestone INTEGER NOT NULL DEFAULT 0;
	CREATE TABLE favorite_clients (owner TEXT PRIMARY KEY COLLATE NOCASE, at TEXT NOT NULL);`,
	`ALTER TABLE requests ADD COLUMN asked_at TEXT NOT NULL DEFAULT '';
	ALTER TABLE requests ADD COLUMN answered_at TEXT NOT NULL DEFAULT '';`,
	`CREATE TABLE notified_overruns (
		project TEXT NOT NULL, month TEXT NOT NULL, kind TEXT NOT NULL, exhausted INTEGER NOT NULL,
		PRIMARY KEY (project, month, kind)
	);`,
	`ALTER TABLE run_links ADD COLUMN merge_branch TEXT NOT NULL DEFAULT '';
	ALTER TABLE run_links ADD COLUMN merge_head TEXT NOT NULL DEFAULT '';
	ALTER TABLE run_links ADD COLUMN merge_outcome TEXT NOT NULL DEFAULT '';
	ALTER TABLE run_links ADD COLUMN merge_pull_request INTEGER NOT NULL DEFAULT 0;
	ALTER TABLE run_links ADD COLUMN merge_commit TEXT NOT NULL DEFAULT '';
	ALTER TABLE run_links ADD COLUMN merge_forge_status INTEGER NOT NULL DEFAULT 0;`,
	`CREATE TABLE waivers (
		seq INTEGER PRIMARY KEY AUTOINCREMENT, item TEXT NOT NULL, project TEXT NOT NULL, change TEXT NOT NULL,
		gate TEXT NOT NULL, reason TEXT NOT NULL, author TEXT NOT NULL, granted TEXT NOT NULL, expires TEXT NOT NULL
	);
	CREATE INDEX waivers_change ON waivers(project, change);`,
	`ALTER TABLE run_links ADD COLUMN merge_base TEXT NOT NULL DEFAULT '';
	ALTER TABLE run_links ADD COLUMN merge_image TEXT NOT NULL DEFAULT '';
	ALTER TABLE run_links ADD COLUMN merge_attempt INTEGER NOT NULL DEFAULT 0;
	CREATE TABLE gate_events (
		stream TEXT NOT NULL, version INTEGER NOT NULL, type TEXT NOT NULL, at TEXT NOT NULL, run TEXT NOT NULL,
		branch TEXT NOT NULL, commit_sha TEXT NOT NULL, base TEXT NOT NULL, image TEXT NOT NULL, author TEXT NOT NULL,
		outcome TEXT NOT NULL, code TEXT NOT NULL, cause TEXT NOT NULL, status INTEGER NOT NULL, paths TEXT NOT NULL,
		PRIMARY KEY (stream, version)
	);`,
}

// DB is the open database. Items, Requests and States return the three repositories over it.
type DB struct{ sql *sql.DB }

// Open opens or creates the database at path and applies the missing migrations.
func Open(path string) (*DB, error) {
	conn, err := sql.Open("sqlite", path+"?_pragma=foreign_keys(1)&_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)")
	if err != nil {
		return nil, &StorageError{Op: "open", Err: err}
	}
	conn.SetMaxOpenConns(1) // one writer: the repositories share a transaction-safe connection
	db := &DB{sql: conn}
	if err := db.migrate(); err != nil {
		return nil, errors.Join(err, conn.Close())
	}
	return db, nil
}

func (d *DB) migrate() error {
	var applied int
	if err := d.sql.QueryRow("PRAGMA user_version").Scan(&applied); err != nil {
		return &StorageError{Op: "read the schema version", Err: err}
	}
	for i := applied; i < len(migrations); i++ {
		tx, err := d.sql.Begin()
		if err != nil {
			return &StorageError{Op: "begin a migration", Err: err}
		}
		if _, err := tx.Exec(migrations[i]); err != nil {
			return &StorageError{Op: "apply a migration", Err: errors.Join(err, tx.Rollback())}
		}
		if _, err := tx.Exec(fmt.Sprintf("PRAGMA user_version = %d", i+1)); err != nil {
			return &StorageError{Op: "record a migration", Err: errors.Join(err, tx.Rollback())}
		}
		if err := tx.Commit(); err != nil {
			return &StorageError{Op: "commit a migration", Err: err}
		}
	}
	return nil
}

// Close closes the database.
func (d *DB) Close() error {
	if err := d.sql.Close(); err != nil {
		return &StorageError{Op: "close", Err: err}
	}
	return nil
}

func (d *DB) Items() *ItemRepository        { return &ItemRepository{d.sql} }
func (d *DB) Requests() *RequestRepository  { return &RequestRepository{d.sql} }
func (d *DB) States() *StateStore           { return &StateStore{d.sql} }
func (d *DB) Confirmations() *Confirmations { return &Confirmations{d.sql} }
func (d *DB) Links() *RunLinks              { return &RunLinks{d.sql} }
func (d *DB) Favorites() *FavoriteClients   { return &FavoriteClients{d.sql} }

var (
	_ application.ItemRepository    = (*ItemRepository)(nil)
	_ application.RequestRepository = (*RequestRepository)(nil)
	_ application.StateStore        = (*StateStore)(nil)
	_ application.Confirmations     = (*Confirmations)(nil)
	_ application.RunLinks          = (*RunLinks)(nil)
	_ application.FavoriteClients   = (*FavoriteClients)(nil)
	_ application.NotifiedOverruns  = (*NotifiedOverruns)(nil)
)
