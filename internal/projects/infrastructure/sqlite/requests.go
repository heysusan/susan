package sqlite

import (
	"context"
	"database/sql"
	"encoding/json"
	"time"

	"github.com/gplanchat/susan/internal/projects/domain"
)

// RequestRepository implements application.RequestRepository.
type RequestRepository struct{ db *sql.DB }

const requestColumns = "id, item, run, question_id, kind, question, options, resume_step, deadline, state, response, sequence, recommended, asked_at, answered_at"

// Deposit records the request and the state file of its run in one transaction. A second request with the same run and
// question id fails and leaves both tables as they were. An empty state (the plugin deposits before the run ends; nexus-collector
// sends the file when awf stops) keeps the file already stored for the run, which a later question of the same run needs.
func (r *RequestRepository) Deposit(ctx context.Context, request *domain.Request, state []byte) error {
	if state == nil {
		state = []byte{} // a nil slice binds as NULL, which the column refuses
	}
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return &StorageError{Op: "deposit a request", Err: err}
	}
	defer tx.Rollback() //nolint:errcheck // a rollback after commit reports nothing useful
	if err := insertRequest(ctx, tx, request); err != nil {
		return err
	}
	upsert := `INSERT OR REPLACE INTO states (run, data, expires_at) VALUES (?,?,NULL)`
	if len(state) == 0 {
		upsert = `INSERT INTO states (run, data, expires_at) VALUES (?,?,NULL) ON CONFLICT(run) DO UPDATE SET expires_at = NULL`
	}
	if _, err := tx.ExecContext(ctx, upsert, request.Run(), state); err != nil {
		return &StorageError{Op: "deposit a request", Err: err}
	}
	if err := tx.Commit(); err != nil {
		return &StorageError{Op: "deposit a request", Err: err}
	}
	return nil
}

func insertRequest(ctx context.Context, tx *sql.Tx, q *domain.Request) error {
	options, err := json.Marshal(q.Options())
	if err != nil {
		return &StorageError{Op: "encode the options", Err: err}
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO requests (`+requestColumns+`) VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		q.ID(), q.Item(), q.Run(), q.QuestionID(), q.Kind(), q.Question(), string(options), q.ResumeStep(),
		q.Deadline().UTC().Format(time.RFC3339Nano), q.State(), q.Response(), q.Sequence(), q.Recommended(),
		formatTime(q.AskedAt()), formatTime(q.AnsweredAt())); err != nil {
		return &StorageError{Op: "deposit a request", Err: err}
	}
	return nil
}

// Save records the answer of an existing request.
func (r *RequestRepository) Save(ctx context.Context, q *domain.Request) error {
	if _, err := r.db.ExecContext(ctx, `UPDATE requests SET state = ?, response = ?, answered_at = ? WHERE id = ?`,
		q.State(), q.Response(), formatTime(q.AnsweredAt()), q.ID()); err != nil {
		return &StorageError{Op: "save a request", Err: err}
	}
	return nil
}

func (r *RequestRepository) Find(ctx context.Context, id domain.RequestID) (*domain.Request, bool, error) {
	return r.one(ctx, `SELECT `+requestColumns+` FROM requests WHERE id = ?`, id)
}

func (r *RequestRepository) FindByQuestion(ctx context.Context, run domain.RunID, questionID string) (*domain.Request, bool, error) {
	return r.one(ctx, `SELECT `+requestColumns+` FROM requests WHERE run = ? AND question_id = ?`, run, questionID)
}

func (r *RequestRepository) ByRun(ctx context.Context, run domain.RunID) ([]*domain.Request, error) {
	return r.query(ctx, `SELECT `+requestColumns+` FROM requests WHERE run = ? ORDER BY sequence`, run)
}

func (r *RequestRepository) Open(ctx context.Context) ([]*domain.Request, error) {
	return r.query(ctx, `SELECT `+requestColumns+` FROM requests WHERE state = ? ORDER BY deadline, id`, domain.RequestOpen)
}

func (r *RequestRepository) ByItem(ctx context.Context, item domain.ItemID) ([]*domain.Request, error) {
	return r.query(ctx, `SELECT `+requestColumns+` FROM requests WHERE item = ? ORDER BY id`, item)
}

func (r *RequestRepository) one(ctx context.Context, q string, args ...any) (*domain.Request, bool, error) {
	found, err := r.query(ctx, q, args...)
	if err != nil || len(found) == 0 {
		return nil, false, err
	}
	return found[0], true, nil
}

func (r *RequestRepository) query(ctx context.Context, q string, args ...any) ([]*domain.Request, error) {
	rows, err := r.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, &StorageError{Op: "read requests", Err: err}
	}
	defer rows.Close()
	var out []*domain.Request
	for rows.Next() {
		var (
			s                           domain.RequestSpec
			options, deadline, response string
			askedAt, answeredAt         string
			state                       domain.RequestState
		)
		if err := rows.Scan(&s.ID, &s.Item, &s.Run, &s.QuestionID, &s.Kind, &s.Question, &options, &s.ResumeStep, &deadline, &state, &response, &s.Sequence, &s.Recommended, &askedAt, &answeredAt); err != nil {
			return nil, &StorageError{Op: "read requests", Err: err}
		}
		request, err := restore(s, options, deadline, state, response, askedAt, answeredAt)
		if err != nil {
			return nil, &CorruptRecordError{Table: "requests", ID: string(s.ID), Err: err}
		}
		out = append(out, request)
	}
	if err := rows.Err(); err != nil {
		return nil, &StorageError{Op: "read requests", Err: err}
	}
	return out, nil
}

// formatTime writes t in RFC 3339 with nanoseconds, the zero time as an empty string.
func formatTime(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.UTC().Format(time.RFC3339Nano)
}

// parseTime reads what formatTime wrote: an empty string gives the zero time.
func parseTime(v string) (time.Time, error) {
	if v == "" {
		return time.Time{}, nil
	}
	return time.Parse(time.RFC3339Nano, v)
}

func restore(s domain.RequestSpec, options, deadline string, state domain.RequestState, response, askedAt, answeredAt string) (*domain.Request, error) {
	if err := json.Unmarshal([]byte(options), &s.Options); err != nil {
		return nil, err
	}
	var err error
	if s.Deadline, err = time.Parse(time.RFC3339Nano, deadline); err != nil {
		return nil, err
	}
	if s.AskedAt, err = parseTime(askedAt); err != nil {
		return nil, err
	}
	answered, err := parseTime(answeredAt)
	if err != nil {
		return nil, err
	}
	request, err := domain.NewRequest(s)
	if err != nil {
		return nil, err
	}
	if state == domain.RequestAnswered {
		if err := request.Answer(response, answered); err != nil {
			return nil, err
		}
	}
	return request, nil
}
