package sqlite_test

import (
	"bytes"
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/gplanchat/susan/internal/projects/domain"
	"github.com/gplanchat/susan/internal/projects/infrastructure/sqlite"
)

var deadline = time.Date(2026, 11, 2, 9, 0, 0, 123, time.UTC)

func newItem(t *testing.T, id, parent string, blockers ...domain.ItemID) *domain.Item {
	t.Helper()
	item, err := domain.NewItem(domain.ItemSpec{
		ID: domain.ItemID(id), Type: domain.Task, Title: "Titre " + id, Description: "d", Priority: domain.P1,
		Parent: domain.ItemID(parent), Change: "add-auth", BlockedBy: blockers,
		Creator: domain.Creator{Kind: domain.Human, Name: "gregory"}, ExternalRef: "X-1",
	})
	if err != nil {
		t.Fatal(err)
	}
	return item
}

func newRequest(t *testing.T, id, run, question string) *domain.Request {
	t.Helper()
	r, err := domain.NewRequest(domain.RequestSpec{
		ID: domain.RequestID(id), Item: "a", Run: domain.RunID(run), QuestionID: question, Kind: domain.Decision,
		Question: "Quelle base ?", Options: []string{"sqlite", "postgres"}, ResumeStep: "apply", Sequence: 1, Recommended: "sqlite", Deadline: deadline,
	})
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func TestItemsLinksAndOpenRequestsSurviveARestart(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "projects.db")
	store, err := sqlite.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, item := range []*domain.Item{newItem(t, "a", "", "b", "c"), newItem(t, "b", "a")} {
		if err := store.Items().Save(ctx, item); err != nil {
			t.Fatal(err)
		}
	}
	open, answered := newRequest(t, "r1", "run-1", "q1"), newRequest(t, "r2", "run-2", "q1")
	_ = answered.Answer("sqlite", time.Time{})
	if err := store.Requests().Deposit(ctx, open, []byte(`{"state":1}`)); err != nil {
		t.Fatal(err)
	}
	if err := store.Requests().Deposit(ctx, answered, []byte(`{}`)); err != nil {
		t.Fatal(err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}

	store, err = sqlite.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	a, found, err := store.Items().Find(ctx, "a")
	if err != nil || !found {
		t.Fatalf("item a : %v %v", found, err)
	}
	if got := a.BlockedBy(); len(got) != 2 || got[0] != "b" || got[1] != "c" {
		t.Errorf("liens : %v", got)
	}
	if a.Creator().Name != "gregory" || a.ExternalRef() != "X-1" || a.Change() != "add-auth" {
		t.Errorf("item : %+v", a)
	}
	children, _ := store.Items().ByParent(ctx, "a")
	if len(children) != 1 || children[0].ID() != "b" {
		t.Errorf("enfants : %v", children)
	}
	opens, err := store.Requests().Open(ctx)
	if err != nil || len(opens) != 1 || opens[0].ID() != "r1" {
		t.Fatalf("demandes ouvertes : %v %v", opens, err)
	}
	if opens[0].Sequence() != 1 || opens[0].Recommended() != "sqlite" || !opens[0].Deadline().Equal(deadline) || opens[0].Options()[1] != "postgres" || opens[0].ResumeStep() != "apply" {
		t.Errorf("demande : %+v", opens[0])
	}
	if r, found, _ := store.Requests().Find(ctx, "r2"); !found || r.Response() != "sqlite" || r.State() != domain.RequestAnswered {
		t.Errorf("demande répondue : %+v", r)
	}
	if r, found, _ := store.Requests().FindByQuestion(ctx, "run-1", "q1"); !found || r.ID() != "r1" {
		t.Errorf("par question : %+v", r)
	}
	if state, found, _ := store.States().State(ctx, "run-1"); !found || string(state) != `{"state":1}` {
		t.Errorf("fichier d'état : %q", state)
	}
}

func TestADepositWithoutStateOrWithADuplicateStoresNothing(t *testing.T) {
	ctx := context.Background()
	store, _ := sqlite.Open(filepath.Join(t.TempDir(), "p.db"))
	defer store.Close()
	if err := store.Requests().Deposit(ctx, newRequest(t, "r1", "run-1", "q1"), []byte("a")); err != nil {
		t.Fatal(err)
	}

	err := store.Requests().Deposit(ctx, newRequest(t, "r2", "run-1", "q1"), []byte("b"))

	if err == nil {
		t.Fatal("doublon accepté")
	}
	if _, found, _ := store.Requests().Find(ctx, "r2"); found {
		t.Error("la demande en doublon est enregistrée")
	}
	if state, _, _ := store.States().State(ctx, "run-1"); string(state) != "a" {
		t.Errorf("le fichier d'état a changé : %q", state)
	}
}

func TestAStateFileIsKeptUntilItsRemovalTime(t *testing.T) {
	ctx := context.Background()
	store, _ := sqlite.Open(filepath.Join(t.TempDir(), "p.db"))
	defer store.Close()
	_ = store.Requests().Deposit(ctx, newRequest(t, "r1", "run-1", "q1"), []byte("a"))
	removal := deadline.Add(7 * 24 * time.Hour)
	_ = store.States().Expire(ctx, "run-1", removal)

	if n, _ := store.States().Purge(ctx, removal.Add(-time.Second)); n != 0 {
		t.Fatalf("retiré trop tôt : %d", n)
	}
	if n, _ := store.States().Purge(ctx, removal); n != 1 {
		t.Fatalf("retirés : %d", n)
	}
	if _, found, _ := store.States().State(ctx, "run-1"); found {
		t.Error("le fichier d'état est resté")
	}
}

func TestAnAnswerIsKeptAfterARestart(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "p.db")
	store, _ := sqlite.Open(path)
	q := newRequest(t, "r1", "run-1", "q1")
	_ = store.Requests().Deposit(ctx, q, []byte("a"))
	_ = q.Answer("sqlite", time.Time{})
	if err := store.Requests().Save(ctx, q); err != nil {
		t.Fatal(err)
	}
	store.Close()

	store, _ = sqlite.Open(path)
	defer store.Close()

	got, _, _ := store.Requests().Find(ctx, "r1")
	if got.State() != domain.RequestAnswered || got.Response() != "sqlite" {
		t.Fatalf("demande : %s %q", got.State(), got.Response())
	}
	if opens, _ := store.Requests().Open(ctx); len(opens) != 0 {
		t.Errorf("ouvertes : %d", len(opens))
	}
}

func TestAStateFileOf280KBComesBackByteForByte(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "p.db")
	state := make([]byte, 280*1024)
	for i := range state {
		state[i] = byte(i * 31) // every byte value, valid UTF-8 or not
	}
	store, _ := sqlite.Open(path)
	if err := store.Requests().Deposit(ctx, newRequest(t, "r1", "run-1", "q1"), state); err != nil {
		t.Fatal(err)
	}
	store.Close()

	store, _ = sqlite.Open(path)
	defer store.Close()

	got, found, err := store.States().State(ctx, "run-1")
	if err != nil || !found || !bytes.Equal(got, state) {
		t.Fatalf("fichier d'état : trouvé %v, %d octets, erreur %v", found, len(got), err)
	}
}

func TestTheStateFileOfARunStaysWhileNoRemovalTimeIsSet(t *testing.T) {
	ctx := context.Background()
	store, _ := sqlite.Open(filepath.Join(t.TempDir(), "p.db"))
	defer store.Close()
	_ = store.Requests().Deposit(ctx, newRequest(t, "r1", "run-1", "q1"), []byte("a"))

	if n, _ := store.States().Purge(ctx, deadline.Add(365*24*time.Hour)); n != 0 {
		t.Fatalf("un fichier sans heure de retrait est retiré : %d", n)
	}
}
