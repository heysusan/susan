package sqlite

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"github.com/gplanchat/susan/internal/projects/application"
	"github.com/gplanchat/susan/internal/projects/domain"
)

// RunLinks implements application.RunLinks over the run_links table.
type RunLinks struct{ db *sql.DB }

func (l *RunLinks) Link(ctx context.Context, run domain.RunID, item domain.ItemID, root domain.RunID, kind domain.RunKind) error {
	if _, err := l.db.ExecContext(ctx, `INSERT INTO run_links (run, item, root, kind) VALUES (?,?,?,?) ON CONFLICT(run) DO NOTHING`, run, item, root, kind); err != nil {
		return &StorageError{Op: "link a run", Err: err}
	}
	return nil
}

func (l *RunLinks) ItemOf(ctx context.Context, run domain.RunID) (domain.ItemID, bool, error) {
	var item domain.ItemID
	err := l.db.QueryRowContext(ctx, `SELECT item FROM run_links WHERE run = ?`, run).Scan(&item)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	if err != nil {
		return "", false, &StorageError{Op: "read the item of a run", Err: err}
	}
	return item, true, nil
}

func (l *RunLinks) Root(ctx context.Context, run domain.RunID) (domain.RunID, bool, error) {
	var root domain.RunID
	err := l.db.QueryRowContext(ctx, `SELECT root FROM run_links WHERE run = ?`, run).Scan(&root)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	if err != nil {
		return "", false, &StorageError{Op: "read the root of a run", Err: err}
	}
	return root, true, nil
}

func (l *RunLinks) Latest(ctx context.Context, root domain.RunID) (domain.RunID, bool, error) {
	var run domain.RunID
	err := l.db.QueryRowContext(ctx, `SELECT run FROM run_links WHERE root = ? ORDER BY seq DESC LIMIT 1`, root).Scan(&run)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	if err != nil {
		return "", false, &StorageError{Op: "read the last run of a chain", Err: err}
	}
	return run, true, nil
}

// Classify writes kind on the link of run when that link has an empty kind.
func (l *RunLinks) Classify(ctx context.Context, run domain.RunID, kind domain.RunKind) error {
	if _, err := l.db.ExecContext(ctx, `UPDATE run_links SET kind = ? WHERE run = ? AND kind = ''`, kind, run); err != nil {
		return &StorageError{Op: "classify a run link", Err: err}
	}
	return nil
}

// LinksOf lists the links of an item in link order.
func (l *RunLinks) LinksOf(ctx context.Context, item domain.ItemID) ([]application.RunLink, error) {
	rows, err := l.db.QueryContext(ctx, `SELECT run, kind FROM run_links WHERE item = ? ORDER BY seq`, item)
	if err != nil {
		return nil, &StorageError{Op: "list the links of an item", Err: err}
	}
	defer rows.Close()
	out := []application.RunLink{}
	for rows.Next() {
		var link application.RunLink
		if err := rows.Scan(&link.Run, &link.Kind); err != nil {
			return nil, &StorageError{Op: "list the links of an item", Err: err}
		}
		out = append(out, link)
	}
	if err := rows.Err(); err != nil {
		return nil, &StorageError{Op: "list the links of an item", Err: err}
	}
	return out, nil
}

// BeginMerge writes the branch, the head, the base, the image and the attempt of the merge run, and appends e, in one
// transaction.
func (l *RunLinks) BeginMerge(ctx context.Context, run domain.RunID, branch, head, base, image string, attempt int, e domain.GateEvent) error {
	const op = "begin a merge record"
	tx, err := l.db.BeginTx(ctx, nil)
	if err != nil {
		return &StorageError{Op: op, Err: err}
	}
	if _, err := tx.ExecContext(ctx, `UPDATE run_links SET merge_branch = ?, merge_head = ?, merge_base = ?, merge_image = ?, merge_attempt = ?
		WHERE run = ?`, branch, head, base, image, attempt, run); err != nil {
		return &StorageError{Op: op, Err: errors.Join(err, tx.Rollback())}
	}
	if err := appendEvent(ctx, tx, e); err != nil {
		return &StorageError{Op: op, Err: errors.Join(err, tx.Rollback())}
	}
	if err := tx.Commit(); err != nil {
		return &StorageError{Op: op, Err: err}
	}
	return nil
}

// RecordMerge writes the outcome of r and appends e, in one transaction, on a merge record that has no outcome yet or
// reads verified while r does not.
func (l *RunLinks) RecordMerge(ctx context.Context, run domain.RunID, r application.MergeRecord, e domain.GateEvent) (bool, error) {
	const op = "record a merge outcome"
	tx, err := l.db.BeginTx(ctx, nil)
	if err != nil {
		return false, &StorageError{Op: op, Err: err}
	}
	res, err := tx.ExecContext(ctx, `UPDATE run_links SET merge_outcome = ?, merge_pull_request = ?, merge_commit = ?, merge_forge_status = ?
		WHERE run = ? AND merge_branch <> '' AND (merge_outcome = '' OR (merge_outcome = ? AND ? <> ?))`,
		r.Outcome, r.PullRequest, r.Commit, r.ForgeStatus, run, domain.MergeVerified, r.Outcome, domain.MergeVerified)
	if err != nil {
		return false, &StorageError{Op: op, Err: errors.Join(err, tx.Rollback())}
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, &StorageError{Op: op, Err: errors.Join(err, tx.Rollback())}
	}
	if n == 0 {
		return false, tx.Rollback()
	}
	if err := appendEvent(ctx, tx, e); err != nil {
		return false, &StorageError{Op: op, Err: errors.Join(err, tx.Rollback())}
	}
	if err := tx.Commit(); err != nil {
		return false, &StorageError{Op: op, Err: err}
	}
	return true, nil
}

const mergeColumns = `run, item, merge_branch, merge_head, merge_base, merge_image, merge_attempt, merge_outcome, merge_pull_request,
	merge_commit, merge_forge_status`

func scanMerge(row interface{ Scan(...any) error }) (application.MergeRecord, error) {
	var r application.MergeRecord
	err := row.Scan(&r.Run, &r.Item, &r.Branch, &r.Head, &r.Base, &r.Image, &r.Attempt, &r.Outcome, &r.PullRequest, &r.Commit, &r.ForgeStatus)
	return r, err
}

func (l *RunLinks) MergeOf(ctx context.Context, run domain.RunID) (application.MergeRecord, bool, error) {
	r, err := scanMerge(l.db.QueryRowContext(ctx, `SELECT `+mergeColumns+` FROM run_links WHERE run = ? AND merge_branch <> ''`, run))
	if errors.Is(err, sql.ErrNoRows) {
		return application.MergeRecord{}, false, nil
	}
	if err != nil {
		return application.MergeRecord{}, false, &StorageError{Op: "read a merge record", Err: err}
	}
	return r, true, nil
}

// PendingMerges lists the merge records without a final outcome in link order.
func (l *RunLinks) PendingMerges(ctx context.Context) ([]application.MergeRecord, error) {
	rows, err := l.db.QueryContext(ctx, `SELECT `+mergeColumns+` FROM run_links WHERE merge_branch <> '' AND merge_outcome IN ('', ?) ORDER BY seq`, domain.MergeVerified)
	if err != nil {
		return nil, &StorageError{Op: "list the pending merges", Err: err}
	}
	defer rows.Close()
	out := []application.MergeRecord{}
	for rows.Next() {
		r, err := scanMerge(rows)
		if err != nil {
			return nil, &StorageError{Op: "list the pending merges", Err: err}
		}
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		return nil, &StorageError{Op: "list the pending merges", Err: err}
	}
	return out, nil
}

// Append appends e to its stream with the next version.
func (l *RunLinks) Append(ctx context.Context, e domain.GateEvent) error {
	const op = "append a gate event"
	tx, err := l.db.BeginTx(ctx, nil)
	if err != nil {
		return &StorageError{Op: op, Err: err}
	}
	if err := appendEvent(ctx, tx, e); err != nil {
		return &StorageError{Op: op, Err: errors.Join(err, tx.Rollback())}
	}
	if err := tx.Commit(); err != nil {
		return &StorageError{Op: op, Err: err}
	}
	return nil
}

// appendEvent inserts e in tx with the last version of its stream plus one. An event with no stream is not kept.
func appendEvent(ctx context.Context, tx *sql.Tx, e domain.GateEvent) error {
	if e.Stream == "" {
		return nil
	}
	paths, err := json.Marshal(e.Paths)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO gate_events (stream, version, type, at, run, branch, commit_sha, base, image, author,
		outcome, code, cause, status, paths)
		SELECT ?, COALESCE(MAX(version), 0) + 1, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ? FROM gate_events WHERE stream = ?`,
		e.Stream, e.Type, e.At.UTC().Format(time.RFC3339Nano), e.Run, e.Branch, e.Commit, e.Base, e.Image, e.Author,
		e.Outcome, e.Code, e.Cause, e.Status, string(paths), e.Stream)
	return err
}

// Stream reads the events of stream in version order.
func (l *RunLinks) Stream(ctx context.Context, stream string) ([]domain.GateEvent, error) {
	const op = "read a gate stream"
	rows, err := l.db.QueryContext(ctx, `SELECT stream, version, type, at, run, branch, commit_sha, base, image, author, outcome, code,
		cause, status, paths FROM gate_events WHERE stream = ? ORDER BY version`, stream)
	if err != nil {
		return nil, &StorageError{Op: op, Err: err}
	}
	defer rows.Close()
	out := []domain.GateEvent{}
	for rows.Next() {
		var e domain.GateEvent
		var at, paths string
		if err := rows.Scan(&e.Stream, &e.Version, &e.Type, &at, &e.Run, &e.Branch, &e.Commit, &e.Base, &e.Image, &e.Author,
			&e.Outcome, &e.Code, &e.Cause, &e.Status, &paths); err != nil {
			return nil, &StorageError{Op: op, Err: err}
		}
		if e.At, err = time.Parse(time.RFC3339Nano, at); err != nil {
			return nil, &StorageError{Op: op, Err: err}
		}
		if err := json.Unmarshal([]byte(paths), &e.Paths); err != nil {
			return nil, &StorageError{Op: op, Err: err}
		}
		out = append(out, e)
	}
	if err := rows.Err(); err != nil {
		return nil, &StorageError{Op: op, Err: err}
	}
	return out, nil
}
