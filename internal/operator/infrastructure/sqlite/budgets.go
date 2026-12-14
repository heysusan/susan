package sqlite

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"github.com/gplanchat/susan/internal/operator/application"
	"github.com/gplanchat/susan/internal/operator/domain"
)

// Budgets keeps the monthly caps of each project and their history, one JSON record per project.
type Budgets struct{ db *DB }

func (d *DB) Budgets() *Budgets { return &Budgets{db: d} }

var _ application.BudgetStore = (*Budgets)(nil)

// CorruptBudgetError is a stored budget that no longer holds one the domain accepts. Project names it; the cause is
// chained.
type CorruptBudgetError struct {
	Project string
	Err     error
}

func (e *CorruptBudgetError) Error() string {
	return "a budget kept in the database cannot be read back"
}
func (e *CorruptBudgetError) Unwrap() error { return e.Err }

// budgetRow is the stored form of a budget. It does not follow the Go type, so a rename in the domain keeps the rows
// readable. Euro amounts are integer micros.
type budgetRow struct {
	Project     string      `json:"project"`
	Tokens      *uint64     `json:"tokens,omitempty"`
	EurosMicros *int64      `json:"euros_micros,omitempty"`
	History     []changeRow `json:"history"`
}

type changeRow struct {
	At     time.Time `json:"at"`
	Author string    `json:"author"`
	Kind   string    `json:"kind"`
	Old    *uint64   `json:"old,omitempty"`
	New    *uint64   `json:"new,omitempty"`
}

func toBudgetRow(b *domain.Budget) budgetRow {
	s := b.Snapshot()
	row := budgetRow{Project: string(s.Project), Tokens: s.Caps.Tokens, History: []changeRow{}}
	if s.Caps.Euros != nil {
		euros := int64(*s.Caps.Euros)
		row.EurosMicros = &euros
	}
	for _, c := range s.History {
		row.History = append(row.History, changeRow{At: c.At, Author: c.Author, Kind: string(c.Kind), Old: c.Old, New: c.New})
	}
	return row
}

func fromBudgetRow(project, raw string) (*domain.Budget, error) {
	var row budgetRow
	if err := json.Unmarshal([]byte(raw), &row); err != nil {
		return nil, &CorruptBudgetError{Project: project, Err: err}
	}
	s := domain.BudgetSnapshot{Project: domain.ProjectID(row.Project), Caps: domain.Caps{Tokens: row.Tokens}}
	if row.EurosMicros != nil {
		euros := domain.Micros(*row.EurosMicros)
		s.Caps.Euros = &euros
	}
	for _, c := range row.History {
		s.History = append(s.History, domain.Change{At: c.At, Author: c.Author, Kind: domain.CapKind(c.Kind), Old: c.Old, New: c.New})
	}
	b, err := domain.RestoreBudget(s)
	if err != nil {
		return nil, &CorruptBudgetError{Project: project, Err: err}
	}
	return b, nil
}

func (b *Budgets) Get(ctx context.Context, project domain.ProjectID) (*domain.Budget, error) {
	var raw string
	err := b.db.sql.QueryRowContext(ctx, `SELECT record FROM budgets WHERE project = ?`, string(project)).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return domain.NewBudget(project), nil
	}
	if err != nil {
		return nil, &StorageError{Op: "read a budget", Err: err}
	}
	return fromBudgetRow(string(project), raw)
}

func (b *Budgets) Save(ctx context.Context, budget *domain.Budget) error {
	raw, err := json.Marshal(toBudgetRow(budget))
	if err != nil {
		return &StorageError{Op: "encode a budget", Err: err}
	}
	_, err = b.db.sql.ExecContext(ctx, `INSERT INTO budgets (project, record) VALUES (?, ?)
		ON CONFLICT (project) DO UPDATE SET record = excluded.record`, string(budget.Project()), string(raw))
	if err != nil {
		return &StorageError{Op: "save a budget", Err: err}
	}
	return nil
}

func (b *Budgets) All(ctx context.Context) ([]*domain.Budget, error) {
	rows, err := b.db.sql.QueryContext(ctx, `SELECT project, record FROM budgets ORDER BY project`)
	if err != nil {
		return nil, &StorageError{Op: "list the budgets", Err: err}
	}
	defer rows.Close() //nolint:errcheck // read only; the error of the iteration is checked below
	var out []*domain.Budget
	for rows.Next() {
		var project, raw string
		if err := rows.Scan(&project, &raw); err != nil {
			return nil, &StorageError{Op: "list the budgets", Err: err}
		}
		budget, err := fromBudgetRow(project, raw)
		if err != nil {
			return nil, err
		}
		out = append(out, budget)
	}
	if err := rows.Err(); err != nil {
		return nil, &StorageError{Op: "list the budgets", Err: err}
	}
	return out, nil
}
