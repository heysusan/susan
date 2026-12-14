package sqlite_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"path/filepath"
	"testing"
	"time"

	"github.com/gplanchat/susan/internal/operator/domain"
	"github.com/gplanchat/susan/internal/operator/infrastructure/portcontract"
)

// Spec project-budget, « New project », « Change recorded », « Tokens across the month boundary » and « Other project »:
// the SQLite store of the docker engine plays the contract of the ports Budgets and Usage, on a new file per case.
func TestSQLiteBudgetContract(t *testing.T) {
	cases := portcontract.CasesFor(portcontract.Budgets, portcontract.Usage)
	if len(cases) == 0 {
		t.Fatal("the contract holds no case for the ports Budgets and Usage")
	}
	for _, c := range cases {
		t.Run(c.Name, func(t *testing.T) {
			db := open(t, filepath.Join(t.TempDir(), "operator.db"))
			c.Run(t, portcontract.Subject{Budgets: db.Budgets(), Usage: db.Usage(), Served: "proj-a", Unserved: "proj-off"})
		})
	}
}

func microsCap(v domain.Micros) *domain.Micros { return &v }

func uintCap(v uint64) *uint64 { return &v }

// Spec project-budget, « Change recorded »: the caps and their history, newest first, survive a reopen of the file.
func TestSQLiteBudgetSurvivesAReopen(t *testing.T) {
	path := filepath.Join(t.TempDir(), "operator.db")
	ctx := context.Background()
	budget := domain.NewBudget("proj-a")
	if err := budget.SetMonthly(domain.Caps{Tokens: uintCap(1_000_000), Euros: microsCap(50_000_000)}, "local", time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)); err != nil {
		t.Fatal(err)
	}
	if err := budget.SetMonthly(domain.Caps{Tokens: uintCap(1_000_000), Euros: microsCap(80_000_000)}, "local", time.Date(2026, 12, 12, 14, 5, 0, 0, time.UTC)); err != nil {
		t.Fatal(err)
	}
	before := open(t, path)
	if err := before.Budgets().Save(ctx, budget); err != nil {
		t.Fatalf("Save = %v", err)
	}
	if err := before.Close(); err != nil {
		t.Fatal(err)
	}

	after := open(t, path)
	found, err := after.Budgets().Get(ctx, "proj-a")
	if err != nil || found == nil {
		t.Fatalf("Get after the reopen = %v, %v ; the budget was saved", found, err)
	}

	caps := found.Caps()
	if caps.Tokens == nil || *caps.Tokens != 1_000_000 || caps.Euros == nil || *caps.Euros != 80_000_000 {
		t.Errorf("caps after the reopen: %+v, want 1 000 000 tokens and 80 000 000 micros", caps)
	}
	history := found.History()
	if len(history) != 3 {
		t.Fatalf("history after the reopen: %d changes, want 3", len(history))
	}
	first := history[0]
	if first.Author != "local" || !first.At.Equal(time.Date(2026, 12, 12, 14, 5, 0, 0, time.UTC)) || first.Kind != domain.CapEuros ||
		first.Old == nil || *first.Old != 50_000_000 || first.New == nil || *first.New != 80_000_000 {
		t.Errorf("first change after the reopen: %+v, want local, 12 December 14:05 UTC, euros, 50 €, 80 €", first)
	}
	if last := history[2]; last.Old != nil || last.New == nil {
		t.Errorf("oldest change after the reopen: %+v, want an unset old value", last)
	}
	all, err := after.Budgets().All(ctx)
	if err != nil || len(all) != 1 || all[0].Project() != "proj-a" {
		t.Errorf("All after the reopen = %v, %v ; want the budget of proj-a", all, err)
	}
}

// schemaV2 is the schema of the database at version 2, before the budgets: the usage rows hold their project and time in
// the JSON of row only.
const schemaV2 = `CREATE TABLE runs (id TEXT PRIMARY KEY, project TEXT NOT NULL, terminal INTEGER NOT NULL, snapshot TEXT NOT NULL);
	CREATE INDEX runs_open ON runs(terminal);
	CREATE TABLE inputs (run TEXT PRIMARY KEY, project TEXT NOT NULL, inputs TEXT NOT NULL);
	CREATE TABLE usage (run TEXT NOT NULL, emitter TEXT NOT NULL, seq INTEGER NOT NULL, row TEXT NOT NULL, PRIMARY KEY (run, emitter, seq));
	CREATE TABLE stacks (run TEXT PRIMARY KEY, project TEXT NOT NULL, record TEXT NOT NULL);
	PRAGMA user_version = 2;`

// Spec project-budget, « Other project » and « Tokens across the month boundary »: the usage rows written before the
// migration are read by project and by time once the new binary opens the file.
func TestSQLiteBudgetMigrationFillsTheProjectAndTimeOfUsage(t *testing.T) {
	path := filepath.Join(t.TempDir(), "operator.db")
	rows := []domain.Consumption{
		{Run: "run-a", Project: "proj-a", Emitter: domain.EmitterAgent, Seq: 1, Total: 5_000, At: time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)},
		{Run: "run-b", Project: "proj-b", Emitter: domain.EmitterAgent, Seq: 1, Total: 50_000, At: time.Date(2026, 12, 2, 10, 0, 0, 0, time.UTC)},
	}
	raw, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := raw.Exec(schemaV2); err != nil {
		t.Fatalf("schema at version 2: %v", err)
	}
	for _, c := range rows {
		row, err := json.Marshal(c)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := raw.Exec(`INSERT INTO usage (run, emitter, seq, row) VALUES (?, ?, ?, ?)`, string(c.Run), string(c.Emitter), c.Seq, string(row)); err != nil {
			t.Fatal(err)
		}
	}
	if err := raw.Close(); err != nil {
		t.Fatal(err)
	}

	db := open(t, path)
	december, january := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC), time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)
	listed := []domain.RunID{"run-a", "run-b"}

	for _, want := range rows {
		got, err := db.Usage().Between(context.Background(), want.Project, listed, december, january)
		if err != nil {
			t.Fatalf("Between(%s) = %v", want.Project, err)
		}
		if len(got) != 1 || got[0].Run != want.Run || got[0].Total != want.Total || !got[0].At.Equal(want.At) {
			t.Errorf("Between(%s) = %+v, want the row of %s only", want.Project, got, want.Run)
		}
	}
}
