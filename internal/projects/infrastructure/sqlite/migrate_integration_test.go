package sqlite

import (
	"context"
	"database/sql"
	"path/filepath"
	"slices"
	"testing"

	"github.com/gplanchat/susan/internal/projects/domain"
)

// TestMigrationAddsTheRequestTimes covers design D1: a database at schema version 7, holding an answered request, is
// migrated by Open; the table requests gains asked_at and answered_at, and the old request reads back without times.
func TestMigrationAddsTheRequestTimes(t *testing.T) {
	path := filepath.Join(t.TempDir(), "projects.db")
	old, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range migrations[:7] {
		if _, err := old.Exec(m); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := old.Exec(`PRAGMA user_version = 7`); err != nil {
		t.Fatal(err)
	}
	if _, err := old.Exec(`INSERT INTO requests (id, item, run, question_id, kind, question, options, resume_step, deadline,
		state, response, sequence, recommended) VALUES ('r1', 'a', 'run-1', 'q1', 'decision', 'Quel format ?', '["CSV","JSON"]',
		'go', '2026-11-02T09:00:00Z', 'answered', 'JSON', 2, '')`); err != nil {
		t.Fatal(err)
	}
	if err := old.Close(); err != nil {
		t.Fatal(err)
	}

	db, err := Open(path)
	if err != nil {
		t.Fatalf("Open on a version 7 database: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	rows, err := db.sql.Query(`SELECT name, "notnull", dflt_value FROM pragma_table_info('requests')`)
	if err != nil {
		t.Fatal(err)
	}
	columns := map[string]string{}
	for rows.Next() {
		var name string
		var notNull int
		var dflt sql.NullString
		if err := rows.Scan(&name, &notNull, &dflt); err != nil {
			t.Fatal(err)
		}
		columns[name] = dflt.String
		if (name == "asked_at" || name == "answered_at") && notNull != 1 {
			t.Errorf("column %s accepts NULL, want NOT NULL", name)
		}
	}
	if err := rows.Close(); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"asked_at", "answered_at"} {
		if dflt, found := columns[name]; !found || dflt != "''" {
			t.Errorf("column %s: found %v, default %q; want the column with the default ''", name, found, dflt)
		}
	}

	q, found, err := db.Requests().Find(context.Background(), "r1")
	if err != nil || !found {
		t.Fatalf("Find(r1) = %v, %v; want the request", found, err)
	}
	if !q.AskedAt().IsZero() || !q.AnsweredAt().IsZero() {
		t.Errorf("AskedAt() = %v, AnsweredAt() = %v; want the zero times", q.AskedAt(), q.AnsweredAt())
	}
	if q.State() != domain.RequestAnswered || q.Response() != "JSON" || q.Sequence() != 2 ||
		!slices.Equal(q.Options(), []string{"CSV", "JSON"}) {
		t.Errorf("request fields changed by the migration: state %s, response %q, sequence %d, options %v",
			q.State(), q.Response(), q.Sequence(), q.Options())
	}

	var version int
	if err := db.sql.QueryRow(`PRAGMA user_version`).Scan(&version); err != nil {
		t.Fatal(err)
	}
	if version != len(migrations) {
		t.Errorf("PRAGMA user_version = %d, want %d", version, len(migrations))
	}
}

// TestAnItemStoredBeforeTheProjectColumnIsReadWithoutProjectAfterOpen covers the scenario "Item existant sans projet":
// a database at schema version 4, holding an item of change susan-cli, is migrated by Open.
func TestAnItemStoredBeforeTheProjectColumnIsReadWithoutProjectAfterOpen(t *testing.T) {
	path := filepath.Join(t.TempDir(), "projects.db")
	old, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range migrations[:4] {
		if _, err := old.Exec(m); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := old.Exec(`PRAGMA user_version = 4`); err != nil {
		t.Fatal(err)
	}
	if _, err := old.Exec(`INSERT INTO items (id, type, title, description, priority, parent, change, creator_kind,
		creator_name, external_ref) VALUES ('a', 'Task', 'Titre a', 'd', 'P1', '', 'susan-cli', 'human', 'gregory', 'X-1')`); err != nil {
		t.Fatal(err)
	}
	if _, err := old.Exec(`INSERT INTO item_blockers (item_id, position, blocker_id) VALUES ('a', 0, 'b')`); err != nil {
		t.Fatal(err)
	}
	if err := old.Close(); err != nil {
		t.Fatal(err)
	}

	db, err := Open(path)
	if err != nil {
		t.Fatalf("Open on a version 4 database: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	item, found, err := db.Items().Find(context.Background(), "a")
	if err != nil || !found {
		t.Fatalf("Find(a) = %v, %v; want the item", found, err)
	}
	if item.Project() != "" {
		t.Errorf("Project() = %q, want empty", item.Project())
	}
	if item.Type() != domain.Task || item.Title() != "Titre a" || item.Description() != "d" || item.Priority() != domain.P1 ||
		item.Parent() != "" || item.Change() != "susan-cli" || item.ExternalRef() != "X-1" ||
		item.Creator() != (domain.Creator{Kind: domain.Human, Name: "gregory"}) ||
		!slices.Equal(item.BlockedBy(), []domain.ItemID{"b"}) {
		t.Errorf("item fields changed by the migration: %+v", item)
	}

	var version int
	if err := db.sql.QueryRow(`PRAGMA user_version`).Scan(&version); err != nil {
		t.Fatal(err)
	}
	if version != len(migrations) {
		t.Errorf("PRAGMA user_version = %d, want %d", version, len(migrations))
	}
}
