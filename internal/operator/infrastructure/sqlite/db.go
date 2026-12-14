// Package sqlite keeps the runs, their inputs and their token consumption in one SQLite file, for the docker engine of
// the operator. It needs no server and no cgo. A run is kept whole, as the snapshot of the domain: the last sequence
// number of each emitter and the declared losses survive a restart, so a replay is still told apart from a new message.
package sqlite

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	_ "modernc.org/sqlite" // registers the "sqlite" driver

	"github.com/gplanchat/susan/internal/operator/application"
	"github.com/gplanchat/susan/internal/operator/domain"
)

// migrations run in order; the number of applied ones lives in PRAGMA user_version.
var migrations = []string{
	`CREATE TABLE runs (id TEXT PRIMARY KEY, project TEXT NOT NULL, terminal INTEGER NOT NULL, snapshot TEXT NOT NULL);
	CREATE INDEX runs_open ON runs(terminal);
	CREATE TABLE inputs (run TEXT PRIMARY KEY, project TEXT NOT NULL, inputs TEXT NOT NULL);
	CREATE TABLE usage (run TEXT NOT NULL, emitter TEXT NOT NULL, seq INTEGER NOT NULL, row TEXT NOT NULL, PRIMARY KEY (run, emitter, seq));`,
	`CREATE TABLE stacks (run TEXT PRIMARY KEY, project TEXT NOT NULL, record TEXT NOT NULL);`,
	`CREATE TABLE budgets (project TEXT PRIMARY KEY, record TEXT NOT NULL);
	ALTER TABLE usage ADD COLUMN project TEXT NOT NULL DEFAULT '';
	ALTER TABLE usage ADD COLUMN at INTEGER NOT NULL DEFAULT 0;
	UPDATE usage SET project = json_extract(row, '$.Project'), at = unixepoch(json_extract(row, '$.At'));
	CREATE INDEX usage_project_at ON usage(project, at);`,
}

// StorageError is a failure of the database: it cannot be opened, read or written. Op names the step; the cause is chained.
type StorageError struct {
	Op  string
	Err error
}

func (e *StorageError) Error() string { return "the database of the operator failed" }
func (e *StorageError) Unwrap() error { return e.Err }

// CorruptRowError is a row that no longer holds a run the domain accepts. Run names it; the cause is chained.
type CorruptRowError struct {
	Run string
	Err error
}

func (e *CorruptRowError) Error() string { return "a run kept in the database cannot be read back" }
func (e *CorruptRowError) Unwrap() error { return e.Err }

// DB is the open database. Runs, Vault and Usage return the adapters over it.
type DB struct{ sql *sql.DB }

// Open opens or creates the database at path and applies the missing migrations.
func Open(path string) (*DB, error) {
	conn, err := sql.Open("sqlite", path+"?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)")
	if err != nil {
		return nil, &StorageError{Op: "open", Err: err}
	}
	conn.SetMaxOpenConns(1) // one writer: the operator serializes its use cases anyway
	db := &DB{sql: conn}
	if err := db.migrate(); err != nil {
		return nil, errors.Join(err, conn.Close())
	}
	return db, nil
}

func (d *DB) Close() error { return d.sql.Close() }

func (d *DB) migrate() error {
	var applied int
	if err := d.sql.QueryRow(`PRAGMA user_version`).Scan(&applied); err != nil {
		return &StorageError{Op: "read the schema version", Err: err}
	}
	for i := applied; i < len(migrations); i++ {
		if _, err := d.sql.Exec(migrations[i]); err != nil {
			return &StorageError{Op: "migrate", Err: err}
		}
		if _, err := d.sql.Exec(fmt.Sprintf(`PRAGMA user_version = %d`, i+1)); err != nil {
			return &StorageError{Op: "record the schema version", Err: err}
		}
	}
	return nil
}

// Runs is the registry of the runs.
type Runs struct{ db *DB }

func (d *DB) Runs() *Runs { return &Runs{db: d} }

var _ application.RunRepository = (*Runs)(nil)

func (r *Runs) Save(ctx context.Context, run *domain.Run) error {
	snapshot := run.Snapshot()
	raw, err := json.Marshal(snapshot)
	if err != nil {
		return &StorageError{Op: "encode a run", Err: err}
	}
	_, err = r.db.sql.ExecContext(ctx, `INSERT INTO runs (id, project, terminal, snapshot) VALUES (?, ?, ?, ?)
		ON CONFLICT (id) DO UPDATE SET project = excluded.project, terminal = excluded.terminal, snapshot = excluded.snapshot`,
		string(snapshot.ID), string(snapshot.Project), snapshot.State.IsTerminal(), string(raw))
	if err != nil {
		return &StorageError{Op: "save a run", Err: err}
	}
	return nil
}

func (r *Runs) Find(ctx context.Context, id domain.RunID) (*domain.Run, bool, error) {
	var raw string
	err := r.db.sql.QueryRowContext(ctx, `SELECT snapshot FROM runs WHERE id = ?`, string(id)).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, &StorageError{Op: "find a run", Err: err}
	}
	run, err := decode(string(id), raw)
	if err != nil {
		return nil, false, err
	}
	return run, true, nil
}

func (r *Runs) Open(ctx context.Context) ([]*domain.Run, error) {
	return r.list(ctx, `SELECT id, snapshot FROM runs WHERE terminal = 0 ORDER BY id`)
}

func (r *Runs) All(ctx context.Context) ([]*domain.Run, error) {
	return r.list(ctx, `SELECT id, snapshot FROM runs ORDER BY id`)
}

func (r *Runs) OfProject(ctx context.Context, project domain.ProjectID) ([]*domain.Run, error) {
	return r.list(ctx, `SELECT id, snapshot FROM runs WHERE project = ? ORDER BY id`, string(project))
}

func (r *Runs) list(ctx context.Context, query string, args ...any) ([]*domain.Run, error) {
	rows, err := r.db.sql.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, &StorageError{Op: "list the runs", Err: err}
	}
	defer rows.Close() //nolint:errcheck // read only; the error of the iteration is checked below
	var out []*domain.Run
	for rows.Next() {
		var id, raw string
		if err := rows.Scan(&id, &raw); err != nil {
			return nil, &StorageError{Op: "list the runs", Err: err}
		}
		run, err := decode(id, raw)
		if err != nil {
			return nil, err
		}
		out = append(out, run)
	}
	if err := rows.Err(); err != nil {
		return nil, &StorageError{Op: "list the runs", Err: err}
	}
	return out, nil
}

func decode(id, raw string) (*domain.Run, error) {
	var snapshot domain.Snapshot
	if err := json.Unmarshal([]byte(raw), &snapshot); err != nil {
		return nil, &CorruptRowError{Run: id, Err: err}
	}
	run, err := domain.Restore(snapshot)
	if err != nil {
		return nil, &CorruptRowError{Run: id, Err: err}
	}
	return run, nil
}

// Vault keeps the input values of a run from its request until it ends.
// ponytail: the values are kept in clear in the database file, which is the one of a local development setup. A key and
// sealed values if this engine ever leaves the workstation.
type Vault struct{ db *DB }

func (d *DB) Vault() *Vault { return &Vault{db: d} }

var _ application.InputVault = (*Vault)(nil)

func (v *Vault) Put(ctx context.Context, project domain.ProjectID, id domain.RunID, in domain.Inputs) error {
	values := map[string]string{}
	for _, name := range in.Names() {
		values[name], _ = in.Value(name)
	}
	raw, err := json.Marshal(values)
	if err != nil {
		return &StorageError{Op: "encode the inputs of a run", Err: err}
	}
	_, err = v.db.sql.ExecContext(ctx, `INSERT INTO inputs (run, project, inputs) VALUES (?, ?, ?)
		ON CONFLICT (run) DO UPDATE SET project = excluded.project, inputs = excluded.inputs`, string(id), string(project), string(raw))
	if err != nil {
		return &StorageError{Op: "keep the inputs of a run", Err: err}
	}
	return nil
}

func (v *Vault) Get(ctx context.Context, _ domain.ProjectID, id domain.RunID) (domain.Inputs, error) {
	var raw string
	err := v.db.sql.QueryRowContext(ctx, `SELECT inputs FROM inputs WHERE run = ?`, string(id)).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return domain.Inputs{}, &application.InputsNotFoundError{Run: id, Err: err}
	}
	if err != nil {
		return domain.Inputs{}, &StorageError{Op: "read the inputs of a run", Err: err}
	}
	values := map[string]string{}
	if err := json.Unmarshal([]byte(raw), &values); err != nil {
		return domain.Inputs{}, &CorruptRowError{Run: string(id), Err: err}
	}
	return domain.NewInputs(values), nil
}

func (v *Vault) Delete(ctx context.Context, _ domain.ProjectID, id domain.RunID) error {
	if _, err := v.db.sql.ExecContext(ctx, `DELETE FROM inputs WHERE run = ?`, string(id)); err != nil {
		return &StorageError{Op: "delete the inputs of a run", Err: err}
	}
	return nil
}

// Usage keeps the token consumption of the runs. A report sent again after a reconnection counts once.
type Usage struct{ db *DB }

func (d *DB) Usage() *Usage { return &Usage{db: d} }

var _ application.UsageRepository = (*Usage)(nil)

func (u *Usage) Append(ctx context.Context, c domain.Consumption) error {
	raw, err := json.Marshal(c)
	if err != nil {
		return &StorageError{Op: "encode a consumption", Err: err}
	}
	_, err = u.db.sql.ExecContext(ctx, `INSERT INTO usage (run, emitter, seq, row, project, at) VALUES (?, ?, ?, ?, ?, ?) ON CONFLICT DO NOTHING`,
		string(c.Run), string(c.Emitter), c.Seq, string(raw), string(c.Project), c.At.Unix())
	if err != nil {
		return &StorageError{Op: "keep a consumption", Err: err}
	}
	return nil
}

func (u *Usage) All(ctx context.Context) ([]domain.Consumption, error) {
	return u.list(ctx, `SELECT row FROM usage ORDER BY rowid`)
}

// Between reads the rows of the project inside the bounds from the index, then keeps those of the listed runs. The
// column at holds whole seconds, so the bounds are checked again on the exact time of each row.
func (u *Usage) Between(ctx context.Context, project domain.ProjectID, runs []domain.RunID, from, to time.Time) ([]domain.Consumption, error) {
	if len(runs) == 0 {
		return nil, nil
	}
	rows, err := u.list(ctx, `SELECT row FROM usage WHERE project = ? AND at >= ? AND at <= ? ORDER BY rowid`,
		string(project), from.Unix(), to.Unix())
	if err != nil {
		return nil, err
	}
	var out []domain.Consumption
	for _, c := range rows {
		if slices.Contains(runs, c.Run) && !c.At.Before(from) && c.At.Before(to) {
			out = append(out, c)
		}
	}
	return out, nil
}

func (u *Usage) list(ctx context.Context, query string, args ...any) ([]domain.Consumption, error) {
	rows, err := u.db.sql.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, &StorageError{Op: "list the consumption", Err: err}
	}
	defer rows.Close() //nolint:errcheck // read only; the error of the iteration is checked below
	var out []domain.Consumption
	for rows.Next() {
		var raw string
		if err := rows.Scan(&raw); err != nil {
			return nil, &StorageError{Op: "list the consumption", Err: err}
		}
		var c domain.Consumption
		if err := json.Unmarshal([]byte(raw), &c); err != nil {
			return nil, &CorruptRowError{Run: "", Err: err}
		}
		out = append(out, c)
	}
	if err := rows.Err(); err != nil {
		return nil, &StorageError{Op: "list the consumption", Err: err}
	}
	return out, nil
}
