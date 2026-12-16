package sqlite_test

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"
	"time"

	"github.com/gplanchat/susan/internal/projects/application"
	"github.com/gplanchat/susan/internal/projects/domain"
	"github.com/gplanchat/susan/internal/projects/infrastructure/contract"
	"github.com/gplanchat/susan/internal/projects/infrastructure/sqlite"
)

// TestSQLitePassesTheContract plays the contract suite over a fresh database file, the request times included
// (TimesAreKept, ARequestRecordedBeforeTheMigrationHasNoTimes): asked_at and answered_at are written in RFC 3339 with
// nanoseconds and read back, an empty column giving the zero time.
func TestSQLitePassesTheContract(t *testing.T) {
	contract.Run(t, func(t *testing.T) contract.Repositories {
		db, err := sqlite.Open(filepath.Join(t.TempDir(), "p.db"))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { db.Close() })
		return contract.Repositories{Items: db.Items(), Requests: db.Requests(), States: db.States(), Confirmations: db.Confirmations(), Links: db.Links(), Favorites: db.Favorites()}
	})
}

const exportCSV = "gate:susan/export-csv"

var at = time.Date(2026, 12, 16, 10, 15, 30, 123456789, time.UTC)

func open(t *testing.T, path string) *sqlite.DB {
	t.Helper()
	db, err := sqlite.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	return db
}

// raw opens a second handle on the database file, for what the adapter does not expose.
func raw(t *testing.T, path string) *sql.DB {
	t.Helper()
	conn, err := sql.Open("sqlite", path+"?_pragma=busy_timeout(5000)")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	return conn
}

// Scenario "Forge webhook unreachable": the merge record survives a restart of the dashboard, with its base, its image,
// its attempt, its outcome and every gate event of its stream.
func TestSQLiteMergeRecordSurvivesAReopen(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "p.db")
	db := open(t, path)
	links := db.Links()
	if err := links.Link(ctx, "run-m", "a", "run-m", domain.MergeRun); err != nil {
		t.Fatal(err)
	}
	events := []domain.GateEvent{
		{Stream: exportCSV, Version: 1, Type: domain.VerificationRequested, At: at, Run: "run-m", Branch: "change/export-csv",
			Commit: "h1", Base: "b1", Image: "registry/susan:1", Author: "gregory"},
		{Stream: exportCSV, Version: 2, Type: domain.ForgeRefused, At: at.Add(time.Minute), Run: "run-m", Commit: "m1",
			Outcome: string(domain.MergeForgeRefused), Status: 405},
		{Stream: exportCSV, Version: 3, Type: domain.VerificationRefused, At: at.Add(2 * time.Minute), Code: "tooling_changed",
			Cause: "tree_mismatch", Paths: []string{".awf/factory.json"}},
	}
	unversioned := func(e domain.GateEvent) domain.GateEvent { e.Version = 0; return e }
	if err := links.BeginMerge(ctx, "run-m", "change/export-csv", "h1", "b1", "registry/susan:1", 2, unversioned(events[0])); err != nil {
		t.Fatal(err)
	}
	recorded := application.MergeRecord{Outcome: domain.MergeForgeRefused, PullRequest: 12, Commit: "m1", ForgeStatus: 405}
	if ok, err := links.RecordMerge(ctx, "run-m", recorded, unversioned(events[1])); !ok || err != nil {
		t.Fatalf("RecordMerge = %v (%v), want true", ok, err)
	}
	if err := links.Append(ctx, unversioned(events[2])); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	reopened := open(t, path)
	t.Cleanup(func() { reopened.Close() })
	got, found, err := reopened.Links().MergeOf(ctx, "run-m")
	stream, serr := reopened.Links().Stream(ctx, exportCSV)

	want := application.MergeRecord{Run: "run-m", Item: "a", Branch: "change/export-csv", Head: "h1", Base: "b1",
		Image: "registry/susan:1", Attempt: 2, Outcome: domain.MergeForgeRefused, PullRequest: 12, Commit: "m1", ForgeStatus: 405}
	if err != nil || !found || got != want {
		t.Errorf("MergeOf(run-m) after reopen = %+v, %v, %v, want %+v", got, found, err, want)
	}
	if serr != nil {
		t.Fatalf("Stream(%s) after reopen = %v", exportCSV, serr)
	}
	contract.SameEvents(t, stream, events)
}

// A link begun before the migration holds a branch and a head only, as the former BeginMerge wrote them: the migration
// adds merge_base, merge_image and merge_attempt with their defaults, and the link reads the attempt 0 with no base and
// no image.
func TestSQLiteMergeRecordBegunBeforeTheMigrationReadsTheAttemptZero(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "p.db")
	db := open(t, path)
	t.Cleanup(func() { db.Close() })
	if err := db.Links().Link(ctx, "run-old", "a", "run-old", domain.MergeRun); err != nil {
		t.Fatal(err)
	}
	conn := raw(t, path)
	if _, err := conn.Exec(`UPDATE run_links SET merge_branch = 'change/export-csv', merge_head = 'h1' WHERE run = 'run-old'`); err != nil {
		t.Fatal(err)
	}
	defaults := map[string]string{}
	rows, err := conn.Query(`SELECT name, dflt_value FROM pragma_table_info('run_links')`)
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var name string
		var dflt sql.NullString
		if err := rows.Scan(&name, &dflt); err != nil {
			t.Fatal(err)
		}
		defaults[name] = dflt.String
	}
	if err := rows.Close(); err != nil {
		t.Fatal(err)
	}

	got, found, err := db.Links().MergeOf(ctx, "run-old")

	for name, want := range map[string]string{"merge_base": "''", "merge_image": "''", "merge_attempt": "0"} {
		if dflt, ok := defaults[name]; !ok || dflt != want {
			t.Errorf("column %s of run_links: found %v, default %q; want the column with the default %s", name, ok, dflt, want)
		}
	}
	if err != nil || !found || got.Attempt != 0 || got.Base != "" || got.Image != "" || got.Branch != "change/export-csv" {
		t.Fatalf("MergeOf(run-old) = %+v, %v, %v; want the branch, the attempt 0, no base and no image", got, found, err)
	}
}

// Scenario "Failed write of an outcome": when the insert of the event fails, RecordMerge returns the error, the link
// keeps its outcome and gate_events holds no new row.
func TestRecordMergeRollsBack(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "p.db")
	db := open(t, path)
	t.Cleanup(func() { db.Close() })
	links := db.Links()
	if err := links.Link(ctx, "run-m", "a", "run-m", domain.MergeRun); err != nil {
		t.Fatal(err)
	}
	if err := links.BeginMerge(ctx, "run-m", "change/export-csv", "h1", "b1", "registry/susan:1", 0,
		domain.GateEvent{Stream: exportCSV, Type: domain.VerificationRequested, At: at, Run: "run-m"}); err != nil {
		t.Fatal(err)
	}
	if ok, err := links.RecordMerge(ctx, "run-m", application.MergeRecord{Outcome: domain.MergeVerified, Commit: "m1"},
		domain.GateEvent{Stream: exportCSV, Type: domain.VerificationPassed, At: at, Run: "run-m", Commit: "m1"}); !ok || err != nil {
		t.Fatalf("RecordMerge(verified) = %v (%v), want true", ok, err)
	}
	conn := raw(t, path)
	if _, err := conn.Exec(`CREATE TRIGGER fail_gate_events BEFORE INSERT ON gate_events BEGIN SELECT RAISE(ABORT, 'test'); END`); err != nil {
		t.Fatalf("creating the failing trigger on gate_events: %v (the table gate_events is missing from the schema)", err)
	}
	count := func() int {
		var n int
		if err := conn.QueryRow(`SELECT COUNT(*) FROM gate_events`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	before := count()

	ok, err := links.RecordMerge(ctx, "run-m", application.MergeRecord{Outcome: domain.MergeMerged, Commit: "m1"},
		domain.GateEvent{Stream: exportCSV, Type: domain.MainAdvanced, At: at, Run: "run-m", Commit: "m1"})

	if ok || err == nil {
		t.Errorf("RecordMerge(merged) with a failing event insert = %v (%v), want false and an error", ok, err)
	}
	if got, _, rerr := links.MergeOf(ctx, "run-m"); rerr != nil || got.Outcome != domain.MergeVerified {
		t.Errorf("MergeOf(run-m).Outcome = %q (%v), want verified", got.Outcome, rerr)
	}
	if after := count(); after != before {
		t.Errorf("gate_events holds %d rows after the failed RecordMerge, want %d", after, before)
	}
}
