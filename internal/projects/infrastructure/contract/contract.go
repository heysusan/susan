// Package contract holds the suite that every adapter of the item, request and state ports must pass. An adapter's own test
// calls Run with a function that returns a fresh, empty set of repositories.
package contract

import (
	"context"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/gplanchat/susan/internal/projects/application"
	"github.com/gplanchat/susan/internal/projects/domain"
)

// Repositories is one fresh adapter set. Purge removes the state files whose removal time has passed.
type Repositories struct {
	Items         application.ItemRepository
	Requests      application.RequestRepository
	Confirmations application.Confirmations
	Links         interface {
		application.RunLinks
		application.MergeRecords
		application.GateEvents
	}
	Favorites application.FavoriteClients
	States    interface {
		application.StateStore
		Purge(ctx context.Context, now time.Time) (int64, error)
	}
}

var deadline = time.Date(2026, 11, 2, 9, 0, 0, 0, time.UTC)

func item(t *testing.T, id, parent string, blockers ...domain.ItemID) *domain.Item {
	t.Helper()
	i, err := domain.NewItem(domain.ItemSpec{
		ID: domain.ItemID(id), Type: domain.Task, Title: id, Priority: domain.P2, Parent: domain.ItemID(parent),
		BlockedBy: blockers, Creator: domain.Creator{Kind: domain.Human, Name: "gregory"},
	})
	if err != nil {
		t.Fatal(err)
	}
	return i
}

func request(t *testing.T, id, itemID, run, question string) *domain.Request {
	t.Helper()
	q, err := domain.NewRequest(domain.RequestSpec{
		ID: domain.RequestID(id), Item: domain.ItemID(itemID), Run: domain.RunID(run), QuestionID: question,
		Kind: domain.Validation, Question: "Fusionner ?", Options: []string{"oui", "non"}, ResumeStep: "merge", Sequence: 1, Deadline: deadline,
	})
	if err != nil {
		t.Fatal(err)
	}
	return q
}

func requestAt(t *testing.T, id, run, question string, sequence int) *domain.Request {
	t.Helper()
	q, err := domain.NewRequest(domain.RequestSpec{
		ID: domain.RequestID(id), Item: "a", Run: domain.RunID(run), QuestionID: question, Kind: domain.Decision,
		Question: "Quoi ?", ResumeStep: "go", Sequence: sequence, Deadline: deadline,
	})
	if err != nil {
		t.Fatal(err)
	}
	return q
}

// Run plays the suite against the adapter that fresh builds.
func Run(t *testing.T, fresh func(t *testing.T) Repositories) {
	ctx := context.Background()

	t.Run("an item comes back with its blockers in order", func(t *testing.T) {
		r := fresh(t)
		_ = r.Items.Save(ctx, item(t, "a", "", "c", "b"))

		got, found, err := r.Items.Find(ctx, "a")

		if err != nil || !found {
			t.Fatalf("trouvé %v, erreur %v", found, err)
		}
		if b := got.BlockedBy(); len(b) != 2 || b[0] != "c" || b[1] != "b" {
			t.Fatalf("liens : %v", b)
		}
	})

	t.Run("an item saved with a project comes back with that project", func(t *testing.T) { // scenario "Projet conservé"
		r := fresh(t)
		i, err := domain.NewItem(domain.ItemSpec{
			ID: "a", Type: domain.Task, Title: "a", Priority: domain.P2, Project: "p1",
			Creator: domain.Creator{Kind: domain.Human, Name: "gregory"},
		})
		if err != nil {
			t.Fatal(err)
		}
		if err := r.Items.Save(ctx, i); err != nil {
			t.Fatal(err)
		}

		got, found, err := r.Items.Find(ctx, "a")

		if err != nil || !found || got.Project() != "p1" {
			t.Fatalf("projet %q, trouvé %v, erreur %v", projectOf(got), found, err)
		}
	})

	t.Run("an item read back, given a project and a change, then saved again comes back with both", func(t *testing.T) {
		r := fresh(t)
		if err := r.Items.Save(ctx, item(t, "a", "")); err != nil {
			t.Fatal(err)
		}
		read, _, err := r.Items.Find(ctx, "a")
		if err != nil || read == nil {
			t.Fatalf("relecture : %v", err)
		}
		if !read.AdoptProject("p1") || !read.AdoptChange("c") {
			t.Fatal("l'item relu a déjà un projet ou un change")
		}
		if err := r.Items.Save(ctx, read); err != nil {
			t.Fatal(err)
		}

		got, found, err := r.Items.Find(ctx, "a")

		if err != nil || !found || got.Project() != "p1" || got.Change() != "c" {
			t.Fatalf("projet %q, change %q, trouvé %v, erreur %v", projectOf(got), changeOf(got), found, err)
		}
	})

	t.Run("an unknown item is not found", func(t *testing.T) {
		if _, found, err := fresh(t).Items.Find(ctx, "x"); found || err != nil {
			t.Fatalf("trouvé %v, erreur %v", found, err)
		}
	})

	t.Run("saving an item again replaces its blockers", func(t *testing.T) {
		r := fresh(t)
		_ = r.Items.Save(ctx, item(t, "a", "", "b"))
		_ = r.Items.Save(ctx, item(t, "a", ""))

		got, _, _ := r.Items.Find(ctx, "a")

		if len(got.BlockedBy()) != 0 {
			t.Fatalf("liens : %v", got.BlockedBy())
		}
	})

	t.Run("an assigned project and a closure survive a save", func(t *testing.T) {
		r := fresh(t)
		i := item(t, "a", "")
		if err := i.AssignProject("susan"); err != nil {
			t.Fatal(err)
		}
		if err := i.Close(deadline, "doublon"); err != nil {
			t.Fatal(err)
		}
		if err := r.Items.Save(ctx, i); err != nil {
			t.Fatal(err)
		}
		open := item(t, "b", "")
		_ = r.Items.Save(ctx, open)

		got, _, err := r.Items.Find(ctx, "a")
		other, _, _ := r.Items.Find(ctx, "b")
		if err != nil || got.Project() != "susan" || !got.ClosedAt().Equal(deadline) || got.CloseReason() != "doublon" {
			t.Fatalf("%v : projet %q, fermé %v %q", err, got.Project(), got.ClosedAt(), got.CloseReason())
		}
		if other.Closed() {
			t.Errorf("b est fermé : %v", other.ClosedAt())
		}
	})

	t.Run("a priority and a milestone survive a save, and a detached milestone too", func(t *testing.T) {
		r := fresh(t)
		i := item(t, "a", "")
		if err := i.SetPriority(domain.P0); err != nil {
			t.Fatal(err)
		}
		if err := i.AttachMilestone(42); err != nil {
			t.Fatal(err)
		}
		if err := r.Items.Save(ctx, i); err != nil {
			t.Fatal(err)
		}
		got, _, err := r.Items.Find(ctx, "a")
		if err != nil || got.Priority() != domain.P0 || got.Milestone() != 42 {
			t.Fatalf("%v: priority %s, milestone %d", err, got.Priority(), got.Milestone())
		}
		if err := got.AttachMilestone(domain.NoMilestone); err != nil {
			t.Fatal(err)
		}
		if err := r.Items.Save(ctx, got); err != nil {
			t.Fatal(err)
		}
		again, _, _ := r.Items.Find(ctx, "a")
		if again.Milestone() != domain.NoMilestone {
			t.Fatalf("milestone %d, want none", again.Milestone())
		}
	})

	t.Run("favorite clients are added once, listed by name and removed", func(t *testing.T) {
		r := fresh(t)
		for _, owner := range []string{"zeta", "acme", "zeta"} {
			if err := r.Favorites.Add(ctx, owner, deadline); err != nil {
				t.Fatal(err)
			}
		}
		got, err := r.Favorites.All(ctx)
		if err != nil || !slices.Equal(got, []string{"acme", "zeta"}) {
			t.Fatalf("favorites %v, error %v", got, err)
		}
		if err := r.Favorites.Remove(ctx, "zeta"); err != nil {
			t.Fatal(err)
		}
		if err := r.Favorites.Remove(ctx, "unknown"); err != nil {
			t.Fatalf("removing an owner that is not a favorite: %v", err)
		}
		if got, _ := r.Favorites.All(ctx); !slices.Equal(got, []string{"acme"}) {
			t.Fatalf("favorites %v, want [acme]", got)
		}
		if err := r.Favorites.Add(ctx, "ACME", deadline); err != nil {
			t.Fatal(err)
		}
		if got, _ := r.Favorites.All(ctx); !slices.Equal(got, []string{"acme"}) {
			t.Fatalf("favorites %v, want one acme: an owner compares without case", got)
		}
		if err := r.Favorites.Remove(ctx, "Acme"); err != nil {
			t.Fatal(err)
		}
		if got, _ := r.Favorites.All(ctx); len(got) != 0 {
			t.Fatalf("favorites %v after removing Acme, want none", got)
		}
	})

	t.Run("children are listed by parent, all items by id", func(t *testing.T) {
		r := fresh(t)
		for _, i := range []*domain.Item{item(t, "c", "p"), item(t, "p", ""), item(t, "b", "p"), item(t, "z", "")} {
			_ = r.Items.Save(ctx, i)
		}

		children, _ := r.Items.ByParent(ctx, "p")
		all, _ := r.Items.All(ctx)

		if len(children) != 2 || children[0].ID() != "b" || children[1].ID() != "c" {
			t.Errorf("enfants : %v", children)
		}
		if len(all) != 4 || all[0].ID() != "b" || all[3].ID() != "z" {
			t.Errorf("tous : %v", all)
		}
	})

	t.Run("a deposit stores the request and the state file", func(t *testing.T) {
		r := fresh(t)

		if err := r.Requests.Deposit(ctx, request(t, "r1", "a", "run-1", "q1"), []byte{0, 255, 1}); err != nil {
			t.Fatal(err)
		}

		if q, found, _ := r.Requests.Find(ctx, "r1"); !found || q.ResumeStep() != "merge" || q.Options()[0] != "oui" {
			t.Errorf("demande : %+v", q)
		}
		if state, found, _ := r.States.State(ctx, "run-1"); !found || string(state) != "\x00\xff\x01" {
			t.Errorf("fichier d'état : %q", state)
		}
	})

	t.Run("a deposit without state keeps the state file already stored for the run", func(t *testing.T) {
		r := fresh(t)
		deposit(t, r, request(t, "r1", "a", "run-1", "q1"), []byte("first"))

		deposit(t, r, request(t, "r2", "a", "run-1", "q2"), nil)

		if state, found, _ := r.States.State(ctx, "run-1"); !found || string(state) != "first" {
			t.Errorf("fichier d'état : %q", state)
		}
	})

	t.Run("a deposit without state stores an empty file for a new run", func(t *testing.T) {
		r := fresh(t)

		deposit(t, r, request(t, "r1", "a", "run-1", "q1"), nil)

		if state, found, _ := r.States.State(ctx, "run-1"); !found || len(state) != 0 {
			t.Errorf("fichier d'état : %q (trouvé %v)", state, found)
		}
	})

	t.Run("Put stores a state file byte for byte, replaces the previous one and cancels a scheduled removal", func(t *testing.T) {
		r := fresh(t)
		deposit(t, r, request(t, "r1", "a", "run-1", "q1"), nil)
		if err := r.States.Expire(ctx, "run-1", time.Now().Add(-time.Hour)); err != nil {
			t.Fatal(err)
		}

		if err := r.States.Put(ctx, "run-1", []byte{0, 255, 7}); err != nil {
			t.Fatal(err)
		}
		if err := r.States.Put(ctx, "run-1", []byte{9, 0, 255}); err != nil {
			t.Fatal(err)
		}

		if n, err := r.States.Purge(ctx, time.Now()); err != nil || n != 0 {
			t.Errorf("purge : %d, %v", n, err)
		}
		if state, found, _ := r.States.State(ctx, "run-1"); !found || string(state) != "\x09\x00\xff" {
			t.Errorf("fichier d'état : %q", state)
		}
	})

	t.Run("a second deposit for the same run and question changes nothing", func(t *testing.T) {
		r := fresh(t)
		deposit(t, r, request(t, "r1", "a", "run-1", "q1"), []byte("a"))

		if err := r.Requests.Deposit(ctx, request(t, "r2", "a", "run-1", "q1"), []byte("b")); err == nil {
			t.Fatal("doublon accepté")
		}

		if _, found, _ := r.Requests.Find(ctx, "r2"); found {
			t.Error("la demande en doublon est enregistrée")
		}
		if state, _, _ := r.States.State(ctx, "run-1"); string(state) != "a" {
			t.Errorf("fichier d'état : %q", state)
		}
	})

	t.Run("a request is found by run and question id", func(t *testing.T) {
		r := fresh(t)
		deposit(t, r, request(t, "r1", "a", "run-1", "q1"), nil)
		deposit(t, r, request(t, "r2", "a", "run-1", "q2"), nil)

		q, found, _ := r.Requests.FindByQuestion(ctx, "run-1", "q2")

		if !found || q.ID() != "r2" {
			t.Fatalf("trouvée %v : %+v", found, q)
		}
		if _, found, _ := r.Requests.FindByQuestion(ctx, "run-2", "q2"); found {
			t.Error("une demande d'un autre run est trouvée")
		}
	})

	t.Run("the requests of a run come back in the order they were asked", func(t *testing.T) {
		r := fresh(t)
		deposit(t, r, requestAt(t, "r-z", "run-1", "q-z", 1), nil)
		deposit(t, r, requestAt(t, "r-b", "run-1", "q-b", 2), nil)
		deposit(t, r, requestAt(t, "r-o", "run-2", "q-o", 1), nil)

		got, err := r.Requests.ByRun(ctx, "run-1")

		if err != nil || len(got) != 2 || got[0].ID() != "r-z" || got[1].ID() != "r-b" {
			t.Fatalf("demandes : %v %v", got, err)
		}
	})

	t.Run("an answer is saved and the request leaves the open list", func(t *testing.T) {
		r := fresh(t)
		q := request(t, "r1", "a", "run-1", "q1")
		deposit(t, r, q, nil)
		deposit(t, r, request(t, "r2", "b", "run-2", "q1"), nil)
		_ = q.Answer("oui", time.Time{})
		if err := r.Requests.Save(ctx, q); err != nil {
			t.Fatal(err)
		}

		open, _ := r.Requests.Open(ctx)
		got, _, _ := r.Requests.Find(ctx, "r1")
		byItem, _ := r.Requests.ByItem(ctx, "a")

		if len(open) != 1 || open[0].ID() != "r2" {
			t.Errorf("ouvertes : %v", open)
		}
		if got.State() != domain.RequestAnswered || got.Response() != "oui" {
			t.Errorf("demande : %s %q", got.State(), got.Response())
		}
		if len(byItem) != 1 || byItem[0].ID() != "r1" {
			t.Errorf("par item : %v", byItem)
		}
	})

	t.Run("TimesAreKept", func(t *testing.T) { // design D1: the time of the question and of the answer survive a read
		r := fresh(t)
		asked := time.Date(2026, 11, 26, 10, 15, 30, 123456789, time.UTC)
		answered := asked.Add(90*time.Second + 987654321)
		q, err := domain.NewRequest(domain.RequestSpec{
			ID: "r1", Item: "a", Run: "run-1", QuestionID: "q1", Kind: domain.Decision, Question: "Quel format ?",
			Options: []string{"CSV", "JSON"}, ResumeStep: "go", Sequence: 1, Deadline: deadline, AskedAt: asked,
		})
		if err != nil {
			t.Fatal(err)
		}
		deposit(t, r, q, nil)

		open, _, err := r.Requests.Find(ctx, "r1")
		if err != nil || open == nil {
			t.Fatalf("Find(r1) before the answer: %v", err)
		}
		if !open.AskedAt().Equal(asked) || !open.AnsweredAt().IsZero() {
			t.Errorf("before the answer: AskedAt() = %v, AnsweredAt() = %v; want %v and the zero time", open.AskedAt(), open.AnsweredAt(), asked)
		}

		if err := q.Answer("JSON", answered); err != nil {
			t.Fatal(err)
		}
		if err := r.Requests.Save(ctx, q); err != nil {
			t.Fatal(err)
		}

		got, _, err := r.Requests.Find(ctx, "r1")
		if err != nil || got == nil {
			t.Fatalf("Find(r1) after the answer: %v", err)
		}
		if !got.AskedAt().Equal(asked) || !got.AnsweredAt().Equal(answered) {
			t.Errorf("after the answer: AskedAt() = %v, AnsweredAt() = %v; want %v and %v", got.AskedAt(), got.AnsweredAt(), asked, answered)
		}
		byRun, err := r.Requests.ByRun(ctx, "run-1")
		if err != nil || len(byRun) != 1 || !byRun[0].AskedAt().Equal(asked) || !byRun[0].AnsweredAt().Equal(answered) {
			t.Errorf("ByRun(run-1) = %v, %v; want r1 asked at %v and answered at %v", byRun, err, asked, answered)
		}
	})

	t.Run("ARequestRecordedBeforeTheMigrationHasNoTimes", func(t *testing.T) { // design D1: a zero time is stored empty
		r := fresh(t)
		q := requestAt(t, "r1", "run-1", "q1", 1)
		deposit(t, r, q, nil)
		if err := q.Answer("oui", time.Time{}); err != nil {
			t.Fatal(err)
		}
		if err := r.Requests.Save(ctx, q); err != nil {
			t.Fatal(err)
		}

		got, _, err := r.Requests.Find(ctx, "r1")

		if err != nil || got == nil {
			t.Fatalf("Find(r1): %v", err)
		}
		if !got.AskedAt().IsZero() || !got.AnsweredAt().IsZero() || got.Response() != "oui" {
			t.Errorf("AskedAt() = %v, AnsweredAt() = %v, Response() = %q; want the zero times and oui", got.AskedAt(), got.AnsweredAt(), got.Response())
		}
	})

	t.Run("a state file is removed at its removal time and not before", func(t *testing.T) {
		r := fresh(t)
		deposit(t, r, request(t, "r1", "a", "run-1", "q1"), []byte("a"))
		removal := deadline.Add(7 * 24 * time.Hour)
		_ = r.States.Expire(ctx, "run-1", removal)

		early, _ := r.States.Purge(ctx, removal.Add(-time.Second))
		_, stillThere, _ := r.States.State(ctx, "run-1")
		due, _ := r.States.Purge(ctx, removal)
		_, gone, _ := r.States.State(ctx, "run-1")

		if early != 0 || !stillThere || due != 1 || gone {
			t.Fatalf("retiré tôt %d, présent %v, retiré à l'heure %d, encore là %v", early, stillThere, due, gone)
		}
	})

	t.Run("a confirmation is kept and an unconfirmed item is not confirmed", func(t *testing.T) {
		r := fresh(t)
		if ok, err := r.Confirmations.Confirmed(ctx, "a"); ok || err != nil {
			t.Fatalf("avant : %v %v", ok, err)
		}

		if err := r.Confirmations.Record(ctx, "a", domain.Creator{Kind: domain.Human, Name: "gregory"}, deadline); err != nil {
			t.Fatal(err)
		}
		again := r.Confirmations.Record(ctx, "a", domain.Creator{Kind: domain.Human, Name: "autre"}, deadline)

		ok, err := r.Confirmations.Confirmed(ctx, "a")
		other, _ := r.Confirmations.Confirmed(ctx, "b")
		if !ok || err != nil || again != nil || other {
			t.Fatalf("a %v (%v), seconde confirmation %v, b %v", ok, err, again, other)
		}
	})

	t.Run("a run is linked to its item and a chain of runs shares its root", func(t *testing.T) {
		r := fresh(t)
		for _, l := range []struct{ run, item, root string }{{"run-1", "a", "run-1"}, {"run-2", "a", "run-1"}, {"run-9", "b", "run-9"}} {
			if err := r.Links.Link(ctx, domain.RunID(l.run), domain.ItemID(l.item), domain.RunID(l.root), domain.WorkRun); err != nil {
				t.Fatal(err)
			}
		}
		if err := r.Links.Link(ctx, "run-2", "b", "run-9", domain.WorkRun); err != nil { // linking again changes nothing
			t.Fatal(err)
		}

		if item, found, _ := r.Links.ItemOf(ctx, "run-2"); !found || item != "a" {
			t.Errorf("item de run-2 : %q (%v)", item, found)
		}
		if root, found, _ := r.Links.Root(ctx, "run-2"); !found || root != "run-1" {
			t.Errorf("racine de run-2 : %q (%v)", root, found)
		}
		if latest, found, _ := r.Links.Latest(ctx, "run-1"); !found || latest != "run-2" {
			t.Errorf("dernier run de la chaîne : %q (%v)", latest, found)
		}
		if runs, _ := r.Links.LinksOf(ctx, "a"); len(runs) != 2 || runs[0].Run != "run-1" || runs[1].Run != "run-2" {
			t.Errorf("runs de l'item a : %v", runs)
		}
		if _, found, _ := r.Links.ItemOf(ctx, "inconnu"); found {
			t.Error("un run inconnu a un item")
		}
		if _, found, _ := r.Links.Latest(ctx, "inconnu"); found {
			t.Error("une racine inconnue a un dernier run")
		}
	})

	t.Run("classifying a link fills an empty kind only", func(t *testing.T) {
		r := fresh(t)
		if err := r.Links.Link(ctx, "run-old", "a", "run-old", ""); err != nil {
			t.Fatal(err)
		}
		want := []application.RunLink{{Run: "run-old", Kind: domain.DraftingRun}}
		for _, kind := range []domain.RunKind{domain.DraftingRun, domain.WorkRun} {
			if err := r.Links.Classify(ctx, "run-old", kind); err != nil {
				t.Fatalf("Classify(run-old, %s): %v", kind, err)
			}
			if got, err := r.Links.LinksOf(ctx, "a"); err != nil || !slices.Equal(got, want) {
				t.Errorf("after Classify(run-old, %s), LinksOf(a) = %v (%v), want %v", kind, got, err, want)
			}
		}
		if err := r.Links.Classify(ctx, "run-unknown", domain.DraftingRun); err != nil {
			t.Errorf("Classify(run-unknown) = %v, want nil", err)
		}
	})

	t.Run("MergeRecord: BeginMerge then MergeOf give the branch and the head", func(t *testing.T) {
		r := fresh(t)
		beginMerge(t, r, "run-m", "a", "change/export-csv", "h1")

		got, found, err := r.Links.MergeOf(ctx, "run-m")

		want := application.MergeRecord{Run: "run-m", Item: "a", Branch: "change/export-csv", Head: "h1"}
		if err != nil || !found || got != want {
			t.Fatalf("MergeOf(run-m) = %+v, %v, %v, want %+v, true, nil", got, found, err, want)
		}
	})

	t.Run("MergeRecord: a second RecordMerge returns false and keeps the first", func(t *testing.T) {
		r := fresh(t)
		beginMerge(t, r, "run-m", "a", "change/export-csv", "h1")
		first := application.MergeRecord{Outcome: domain.MergeMerged, PullRequest: 12, Commit: "m1"}
		second := application.MergeRecord{Outcome: domain.MergeForgeRefused, ForgeStatus: 405}

		ok1, err1 := r.Links.RecordMerge(ctx, "run-m", first, event(gateStream, domain.MainAdvanced))
		ok2, err2 := r.Links.RecordMerge(ctx, "run-m", second, event(gateStream, domain.ForgeRefused))

		if !ok1 || err1 != nil || ok2 || err2 != nil {
			t.Fatalf("RecordMerge: first %v (%v), second %v (%v), want true then false", ok1, err1, ok2, err2)
		}
		got, _, err := r.Links.MergeOf(ctx, "run-m")
		want := application.MergeRecord{Run: "run-m", Item: "a", Branch: "change/export-csv", Head: "h1", Outcome: domain.MergeMerged, PullRequest: 12, Commit: "m1"}
		if err != nil || got != want {
			t.Fatalf("MergeOf(run-m) = %+v (%v), want %+v", got, err, want)
		}
	})

	t.Run("MergeRecord: PendingMerges lists only the links without outcome", func(t *testing.T) {
		r := fresh(t)
		beginMerge(t, r, "run-done", "a", "change/export-csv", "h1")
		beginMerge(t, r, "run-open", "b", "docs/propose-export-csv", "h2")
		if _, err := r.Links.RecordMerge(ctx, "run-done", application.MergeRecord{Outcome: domain.MergeConflict}, event(gateStream, domain.VerificationFailed)); err != nil {
			t.Fatal(err)
		}

		got, err := r.Links.PendingMerges(ctx)

		want := []application.MergeRecord{{Run: "run-open", Item: "b", Branch: "docs/propose-export-csv", Head: "h2"}}
		if err != nil || !slices.Equal(got, want) {
			t.Fatalf("PendingMerges = %+v (%v), want %+v", got, err, want)
		}
	})

	t.Run("MergeRecord: a link never passed to BeginMerge has no record", func(t *testing.T) {
		r := fresh(t)
		if err := r.Links.Link(ctx, "run-w", "a", "run-w", domain.WorkRun); err != nil {
			t.Fatal(err)
		}
		beginMerge(t, r, "run-m", "a", "change/export-csv", "h1")

		_, found, err := r.Links.MergeOf(ctx, "run-w")
		pending, perr := r.Links.PendingMerges(ctx)
		recorded, rerr := r.Links.RecordMerge(ctx, "run-w", application.MergeRecord{Outcome: domain.MergeMerged}, event(gateStream, domain.MainAdvanced))

		if found || err != nil {
			t.Errorf("MergeOf(run-w) found %v (%v), want false", found, err)
		}
		if perr != nil || len(pending) != 1 || pending[0].Run != "run-m" {
			t.Errorf("PendingMerges = %+v (%v), want run-m only", pending, perr)
		}
		if recorded || rerr != nil {
			t.Errorf("RecordMerge(run-w) = %v (%v), want false", recorded, rerr)
		}
	})

	t.Run("GateEvents: events read back in order with their fields, Cause and Paths included", func(t *testing.T) {
		r := fresh(t)
		want := []domain.GateEvent{
			{Stream: gateStream, Version: 1, Type: domain.VerificationRequested, At: eventAt, Run: "run-m",
				Branch: "change/export-csv", Commit: "h1", Base: "b1", Image: "registry/susan:1", Author: "gregory"},
			{Stream: gateStream, Version: 2, Type: domain.VerificationFailed, At: eventAt.Add(time.Minute), Run: "run-m",
				Outcome: string(domain.MergeRunFailed), Cause: "tree_mismatch"},
			{Stream: gateStream, Version: 3, Type: domain.VerificationRefused, At: eventAt.Add(2 * time.Minute),
				Code: "tooling_changed", Paths: []string{".awf/factory.json", ".awf/workflows/x.yaml"}, Status: 405},
		}
		for _, e := range want {
			e.Version = 0
			if err := r.Links.Append(ctx, e); err != nil {
				t.Fatalf("Append(%s) = %v", e.Type, err)
			}
		}

		got, err := r.Links.Stream(ctx, gateStream)

		if err != nil {
			t.Fatalf("Stream(%s) = %v", gateStream, err)
		}
		sameEvents(t, got, want)
	})

	t.Run("GateEvents: the versions of one stream go 1, 2, 3 with no gap, and another stream starts at 1", func(t *testing.T) {
		r := fresh(t)
		const other = "gate:susan/import-json"
		for _, stream := range []string{gateStream, other, gateStream, gateStream} {
			if err := r.Links.Append(ctx, event(stream, domain.VerificationRequested)); err != nil {
				t.Fatalf("Append(%s) = %v", stream, err)
			}
		}

		first, err1 := r.Links.Stream(ctx, gateStream)
		second, err2 := r.Links.Stream(ctx, other)

		if v := versions(first); err1 != nil || !slices.Equal(v, []int{1, 2, 3}) {
			t.Errorf("versions of %s = %v (%v), want [1 2 3]", gateStream, v, err1)
		}
		if v := versions(second); err2 != nil || !slices.Equal(v, []int{1}) {
			t.Errorf("versions of %s = %v (%v), want [1]", other, v, err2)
		}
	})

	t.Run("GateEvents: the event of BeginMerge and an Append on the same stream share one version sequence", func(t *testing.T) {
		r := fresh(t)
		if err := r.Links.Link(ctx, "run-m", "a", "run-m", domain.MergeRun); err != nil {
			t.Fatal(err)
		}
		if err := r.Links.Append(ctx, event(gateStream, domain.VerificationRefused)); err != nil {
			t.Fatal(err)
		}
		if err := r.Links.BeginMerge(ctx, "run-m", "change/export-csv", "h1", "b1", "registry/susan:1", 0,
			event(gateStream, domain.VerificationRequested)); err != nil {
			t.Fatal(err)
		}
		if err := r.Links.Append(ctx, event(gateStream, domain.VerificationRefused)); err != nil {
			t.Fatal(err)
		}

		got, err := r.Links.Stream(ctx, gateStream)

		types := make([]domain.GateEventType, len(got))
		for i, e := range got {
			types[i] = e.Type
		}
		wantTypes := []domain.GateEventType{domain.VerificationRefused, domain.VerificationRequested, domain.VerificationRefused}
		if err != nil || !slices.Equal(versions(got), []int{1, 2, 3}) || !slices.Equal(types, wantTypes) {
			t.Fatalf("Stream(%s) = versions %v, types %v (%v), want [1 2 3] and %v", gateStream, versions(got), types, err, wantTypes)
		}
	})

	t.Run("MergeRecord: BeginMerge with a base, an image and the attempt 2, then verified, then merged", func(t *testing.T) {
		r := fresh(t)
		if err := r.Links.Link(ctx, "run-m", "a", "run-m", domain.MergeRun); err != nil {
			t.Fatal(err)
		}
		if err := r.Links.BeginMerge(ctx, "run-m", "change/export-csv", "h1", "b1", "registry/susan:1", 2,
			event(gateStream, domain.VerificationRequested)); err != nil {
			t.Fatal(err)
		}
		verified, err1 := r.Links.RecordMerge(ctx, "run-m", application.MergeRecord{Outcome: domain.MergeVerified, Commit: "m1"},
			event(gateStream, domain.VerificationPassed))
		merged, err2 := r.Links.RecordMerge(ctx, "run-m", application.MergeRecord{Outcome: domain.MergeMerged, Commit: "m1"},
			event(gateStream, domain.MainAdvanced))

		if !verified || err1 != nil || !merged || err2 != nil {
			t.Fatalf("RecordMerge: verified %v (%v), merged %v (%v), want true twice", verified, err1, merged, err2)
		}
		got, found, err := r.Links.MergeOf(ctx, "run-m")
		want := application.MergeRecord{Run: "run-m", Item: "a", Branch: "change/export-csv", Head: "h1", Base: "b1",
			Image: "registry/susan:1", Attempt: 2, Outcome: domain.MergeMerged, Commit: "m1"}
		if err != nil || !found || got != want {
			t.Fatalf("MergeOf(run-m) = %+v, %v, %v, want %+v", got, found, err, want)
		}
		events, err := r.Links.Stream(ctx, gateStream)
		if err != nil || len(events) != 3 || events[1].Type != domain.VerificationPassed || events[2].Type != domain.MainAdvanced {
			t.Fatalf("Stream(%s) = %+v (%v), want verification_requested, verification_passed, main_advanced", gateStream, events, err)
		}
	})

	t.Run("MergeRecord: a second RecordMerge after merged returns false", func(t *testing.T) {
		r := fresh(t)
		beginMerge(t, r, "run-m", "a", "change/export-csv", "h1")
		if ok, err := r.Links.RecordMerge(ctx, "run-m", application.MergeRecord{Outcome: domain.MergeVerified, Commit: "m1"},
			event(gateStream, domain.VerificationPassed)); !ok || err != nil {
			t.Fatalf("RecordMerge(verified) = %v (%v), want true", ok, err)
		}
		if ok, err := r.Links.RecordMerge(ctx, "run-m", application.MergeRecord{Outcome: domain.MergeMerged, Commit: "m1"},
			event(gateStream, domain.MainAdvanced)); !ok || err != nil {
			t.Fatalf("RecordMerge(merged) = %v (%v), want true", ok, err)
		}

		again, err := r.Links.RecordMerge(ctx, "run-m", application.MergeRecord{Outcome: domain.MergeMerged, Commit: "m1"},
			event(gateStream, domain.MainAdvanced))

		if again || err != nil {
			t.Fatalf("second RecordMerge(merged) = %v (%v), want false", again, err)
		}
		if got, _, _ := r.Links.MergeOf(ctx, "run-m"); got.Outcome != domain.MergeMerged {
			t.Fatalf("MergeOf(run-m).Outcome = %q, want merged", got.Outcome)
		}
	})

	t.Run("MergeRecord: a RecordMerge refused because the outcome is already final appends no event", func(t *testing.T) {
		r := fresh(t)
		beginMerge(t, r, "run-m", "a", "change/export-csv", "h1")
		if ok, err := r.Links.RecordMerge(ctx, "run-m", application.MergeRecord{Outcome: domain.MergeConflict},
			event(gateStream, domain.VerificationFailed)); !ok || err != nil {
			t.Fatalf("RecordMerge(conflict) = %v (%v), want true", ok, err)
		}
		before, err := r.Links.Stream(ctx, gateStream)
		if err != nil || len(before) != 2 {
			t.Fatalf("Stream(%s) before = %+v (%v), want verification_requested and verification_failed", gateStream, before, err)
		}

		ok, err := r.Links.RecordMerge(ctx, "run-m", application.MergeRecord{Outcome: domain.MergeMerged},
			event(gateStream, domain.MainAdvanced))

		after, serr := r.Links.Stream(ctx, gateStream)
		if ok || err != nil || serr != nil || len(after) != 2 {
			t.Fatalf("RecordMerge on a final outcome = %v (%v), then %d events (%v), want false and 2 events", ok, err, len(after), serr)
		}
	})

	t.Run("MergeRecord: PendingMerges lists a verified link", func(t *testing.T) {
		r := fresh(t)
		beginMerge(t, r, "run-v", "a", "change/export-csv", "h1")
		beginMerge(t, r, "run-done", "b", "change/import-json", "h2")
		if ok, err := r.Links.RecordMerge(ctx, "run-v", application.MergeRecord{Outcome: domain.MergeVerified, Commit: "m1"},
			event(gateStream, domain.VerificationPassed)); !ok || err != nil {
			t.Fatalf("RecordMerge(run-v, verified) = %v (%v), want true", ok, err)
		}
		if _, err := r.Links.RecordMerge(ctx, "run-done", application.MergeRecord{Outcome: domain.MergeMerged},
			event("gate:susan/import-json", domain.MainAdvanced)); err != nil {
			t.Fatal(err)
		}

		got, err := r.Links.PendingMerges(ctx)

		want := []application.MergeRecord{{Run: "run-v", Item: "a", Branch: "change/export-csv", Head: "h1",
			Outcome: domain.MergeVerified, Commit: "m1"}}
		if err != nil || !slices.Equal(got, want) {
			t.Fatalf("PendingMerges = %+v (%v), want %+v", got, err, want)
		}
	})

	t.Run("the state file of an unknown run is not found", func(t *testing.T) {
		if _, found, err := fresh(t).States.State(ctx, "run-9"); found || err != nil {
			t.Fatalf("trouvé %v, erreur %v", found, err)
		}
	})
}

func projectOf(i *domain.Item) string {
	if i == nil {
		return ""
	}
	return i.Project()
}

func changeOf(i *domain.Item) string {
	if i == nil {
		return ""
	}
	return i.Change()
}

// gateStream is the stream of the gate events of export-csv in the project susan.
const gateStream = "gate:susan/export-csv"

var eventAt = time.Date(2026, 12, 16, 10, 15, 30, 123456789, time.UTC)

// event is a gate event of type typ on stream, at eventAt, with no version: the store sets it.
func event(stream string, typ domain.GateEventType) domain.GateEvent {
	return domain.GateEvent{Stream: stream, Type: typ, At: eventAt, Run: "run-m", Branch: "change/export-csv"}
}

func versions(events []domain.GateEvent) []int {
	out := make([]int, len(events))
	for i, e := range events {
		out[i] = e.Version
	}
	return out
}

// SameEvents fails t unless got holds want in order, field by field: the times compare with Equal, the paths as
// slices (nil and empty are the same).
func SameEvents(t *testing.T, got, want []domain.GateEvent) {
	t.Helper()
	sameEvents(t, got, want)
}

func sameEvents(t *testing.T, got, want []domain.GateEvent) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("%d events %+v, want %d: %+v", len(got), got, len(want), want)
	}
	for i := range want {
		g, w := got[i], want[i]
		if !g.At.Equal(w.At) || !slices.Equal(g.Paths, w.Paths) {
			t.Errorf("event %d: At %v, Paths %v; want %v and %v", i, g.At, g.Paths, w.At, w.Paths)
		}
		g.At, w.At, g.Paths, w.Paths = time.Time{}, time.Time{}, nil, nil
		if !reflect.DeepEqual(g, w) {
			t.Errorf("event %d = %+v, want %+v", i, g, w)
		}
	}
}

func beginMerge(t *testing.T, r Repositories, run domain.RunID, item domain.ItemID, branch, head string) {
	t.Helper()
	ctx := context.Background()
	if err := r.Links.Link(ctx, run, item, run, domain.MergeRun); err != nil {
		t.Fatal(err)
	}
	if err := r.Links.BeginMerge(ctx, run, branch, head, "", "", 0, event(gateStream, domain.VerificationRequested)); err != nil {
		t.Fatal(err)
	}
}

func deposit(t *testing.T, r Repositories, q *domain.Request, state []byte) {
	t.Helper()
	if err := r.Requests.Deposit(context.Background(), q, state); err != nil {
		t.Fatal(err)
	}
}
