package sqlite_test

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/gplanchat/susan/internal/operator/domain"
	"github.com/gplanchat/susan/internal/operator/infrastructure/portcontract"
	"github.com/gplanchat/susan/internal/operator/infrastructure/sqlite"
)

func open(t *testing.T, path string) *sqlite.DB {
	t.Helper()
	db, err := sqlite.Open(path)
	if err != nil {
		t.Fatalf("Open = %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return db
}

func TestTheDatabaseHonoursTheContractOfTheRegistryAndTheVault(t *testing.T) {
	for _, c := range portcontract.CasesFor(portcontract.Runs, portcontract.Vault) {
		t.Run(c.Name, func(t *testing.T) {
			db := open(t, filepath.Join(t.TempDir(), "operator.db"))
			c.Run(t, portcontract.Subject{Runs: db.Runs(), Vault: db.Vault(), Served: "proj-a", Unserved: "proj-off"})
		})
	}
}

func runWithPluginAt(t *testing.T, seq uint64) *domain.Run {
	t.Helper()
	at := time.Date(2026, 11, 14, 9, 0, 0, 0, time.UTC)
	run, err := domain.Restore(domain.Snapshot{
		ID: "run-1", Project: "proj-a", Workflow: "factory/ask", State: domain.Running, RequestedAt: at, StartedAt: at, LastBeat: at,
		LastSeq: 3, Seqs: map[domain.Emitter]uint64{domain.EmitterAgent: 3, domain.EmitterPlugin: seq},
		Lost: []domain.Loss{{Emitter: domain.EmitterPlugin, First: 1, Last: 2}}, LostCount: map[domain.Emitter]uint64{domain.EmitterPlugin: 2},
	})
	if err != nil {
		t.Fatal(err)
	}
	return run
}

// Spec operator-engine, « Redémarrage de l'opérateur », « Rejeu après un redémarrage, moteur docker » et « Perte relue
// après un redémarrage » : the database reopened gives back each run as it was, so a message already received is still a
// replay and a recorded loss is still there.
func TestARestartedOperatorFindsItsRunsAndStillTellsAReplay(t *testing.T) {
	path := filepath.Join(t.TempDir(), "operator.db")
	before := open(t, path)
	if err := before.Runs().Save(context.Background(), runWithPluginAt(t, 5)); err != nil {
		t.Fatal(err)
	}
	if err := before.Vault().Put(context.Background(), "proj-a", "run-1", domain.NewInputs(map[string]string{"change": "add-login"})); err != nil {
		t.Fatal(err)
	}
	if err := before.Close(); err != nil {
		t.Fatal(err)
	}

	after := open(t, path)
	run, ok, err := after.Runs().Find(context.Background(), "run-1")
	if err != nil || !ok {
		t.Fatalf("Find after the restart = %v, %v", ok, err)
	}
	if run.State() != domain.Running {
		t.Errorf("state after the restart: %s", run.State())
	}
	if v := run.JudgeRange(domain.EmitterPlugin, 5, 5); v != domain.Replay {
		t.Errorf("message 5 of the plugin after the restart: %v, want a replay", v)
	}
	if v := run.JudgeRange(domain.EmitterPlugin, 6, 6); v != domain.Fresh {
		t.Errorf("message 6 of the plugin after the restart: %v, want fresh", v)
	}
	if losses := run.Losses(); len(losses) != 1 || run.LostCount(domain.EmitterPlugin) != 2 {
		t.Errorf("losses after the restart: %v, %d", losses, run.LostCount(domain.EmitterPlugin))
	}
	in, err := after.Vault().Get(context.Background(), "proj-a", "run-1")
	if value, _ := in.Value("change"); err != nil || value != "add-login" {
		t.Errorf("inputs after the restart: %v", err)
	}
}

func TestATokenReportSentAgainCountsOnce(t *testing.T) {
	db := open(t, filepath.Join(t.TempDir(), "operator.db"))
	report := domain.Consumption{Run: "run-1", Project: "proj-a", Emitter: domain.EmitterPlugin, Seq: 4, Step: "red", Total: 1200, At: time.Now().UTC()}
	for range 2 {
		if err := db.Usage().Append(context.Background(), report); err != nil {
			t.Fatal(err)
		}
	}
	other := report
	other.Emitter = domain.EmitterAgent
	if err := db.Usage().Append(context.Background(), other); err != nil {
		t.Fatal(err)
	}
	all, err := db.Usage().All(context.Background())
	if err != nil || len(all) != 2 || all[0].Total != 1200 || all[0].Step != "red" {
		t.Fatalf("All = %+v, %v ; want two reports, the resend counted once", all, err)
	}
}

func TestARowThatNoLongerHoldsARunIsAnErrorWithItsRun(t *testing.T) {
	path := filepath.Join(t.TempDir(), "operator.db")
	db := open(t, path)
	run := runWithPluginAt(t, 1)
	if err := db.Runs().Save(context.Background(), run); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	mustSQL(t, path, `UPDATE runs SET snapshot = '{"ID":"run-1"}'`)
	_, _, err := open(t, path).Runs().Find(context.Background(), "run-1")
	var corrupt *sqlite.CorruptRowError
	if !errors.As(err, &corrupt) || corrupt.Run != "run-1" || errors.Unwrap(corrupt) == nil {
		t.Fatalf("Find of a corrupt row = %v", err)
	}
}

func TestADatabaseThatCannotBeCreatedIsAStorageError(t *testing.T) {
	file := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	var failed *sqlite.StorageError
	if _, err := sqlite.Open(filepath.Join(file, "operator.db")); !errors.As(err, &failed) {
		t.Fatalf("Open under a file = %v", err)
	}
}

// mustSQL runs a statement on the database file, as another program would.
func mustSQL(t *testing.T, path, statement string) {
	t.Helper()
	conn, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close() //nolint:errcheck // test
	if _, err := conn.Exec(statement); err != nil {
		t.Fatal(err)
	}
}
