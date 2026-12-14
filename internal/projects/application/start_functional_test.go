package application_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/gplanchat/susan/internal/projects/application"
	"github.com/gplanchat/susan/internal/projects/domain"
	"github.com/gplanchat/susan/internal/projects/infrastructure/memory"
)

// fakeFailure is a failure of a fake port. Each value is distinct, so errors.Is finds the one a test injected.
type fakeFailure struct{ port string }

func (*fakeFailure) Error() string { return "The fake port failed." }

// fakeRefusal is an error of the operator client that carries a refusal of the operator.
type fakeRefusal struct {
	code   string
	status int
}

func (*fakeRefusal) Error() string { return "The operator refused the run." }
func (r *fakeRefusal) Status() int { return r.status }
func (r *fakeRefusal) Refusal() (code, title, hint string) {
	return r.code, "Unknown project", "Check the project name."
}

// countingStarter is a RunStarter that counts its starts and records the cancellations. Runs are run-1, run-2...
type countingStarter struct {
	mu        sync.Mutex
	started   []application.StartSpec
	cancelled []domain.RunID
	startErr  error
	cancelErr error
}

func (s *countingStarter) Start(_ context.Context, spec application.StartSpec) (application.OperatorRun, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.startErr != nil {
		return application.OperatorRun{}, s.startErr
	}
	s.started = append(s.started, spec)
	id := fmt.Sprintf("run-%d", len(s.started))
	return application.OperatorRun{ID: domain.RunID(id), Document: []byte(`{"id":"` + id + `","state":"queued"}`)}, nil
}

func (s *countingStarter) Cancel(_ context.Context, run domain.RunID) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.cancelled = append(s.cancelled, run)
	return s.cancelErr
}

func (s *countingStarter) starts() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.started)
}

func (s *countingStarter) cancellations() []domain.RunID {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.cancelled)
}

// spyItems wraps the in-memory items. find and all, when set, replace the n-th call (from 1). When release is set, the
// first Save closes firstSave and waits for release.
type spyItems struct {
	application.ItemRepository
	mu          sync.Mutex
	finds, alls int
	saves       int
	find        func(n int, id domain.ItemID) (*domain.Item, bool, error)
	all         func(n int) ([]*domain.Item, error)
	firstSave   chan struct{}
	release     chan struct{}
}

func (s *spyItems) Find(ctx context.Context, id domain.ItemID) (*domain.Item, bool, error) {
	s.mu.Lock()
	s.finds++
	n, find := s.finds, s.find
	s.mu.Unlock()
	if find != nil {
		return find(n, id)
	}
	return s.ItemRepository.Find(ctx, id)
}

func (s *spyItems) All(ctx context.Context) ([]*domain.Item, error) {
	s.mu.Lock()
	s.alls++
	n, all := s.alls, s.all
	s.mu.Unlock()
	if all != nil {
		return all(n)
	}
	return s.ItemRepository.All(ctx)
}

func (s *spyItems) Save(ctx context.Context, item *domain.Item) error {
	s.mu.Lock()
	s.saves++
	n := s.saves
	s.mu.Unlock()
	if n == 1 && s.release != nil {
		close(s.firstSave)
		<-s.release
	}
	return s.ItemRepository.Save(ctx, item)
}

func (s *spyItems) saveCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.saves
}

// failingLinks fails Link and keeps the other methods of the links it wraps.
type failingLinks struct {
	application.RunLinks
	err error
}

func (f failingLinks) Link(context.Context, domain.RunID, domain.ItemID, domain.RunID, domain.RunKind) error {
	return f.err
}

type startRig struct {
	svc   *application.Service
	store *memory.Store
	items *spyItems
	runs  *countingStarter
}

func newStartRig(t *testing.T) *startRig {
	t.Helper()
	store := memory.New()
	r := &startRig{store: store, items: &spyItems{ItemRepository: store.Items()}, runs: &countingStarter{}}
	r.svc = &application.Service{
		Items: r.items, Requests: store.Requests(), Facts: fakeFacts{}, Notifier: &fakeNotifier{},
		Runs: r.runs, Links: store.Links(), RunItems: store.Links(), IDs: &seqIDs{},
		Settings: application.Settings{BaseURL: "https://factory.example", Delays: map[domain.RequestKind]time.Duration{domain.Decision: time.Hour}},
		Now:      func() time.Time { return now },
		Log:      slog.New(slog.DiscardHandler),
	}
	return r
}

func newProjectItem(t *testing.T, id, project, change string) *domain.Item {
	t.Helper()
	item, err := domain.NewItem(domain.ItemSpec{
		ID: domain.ItemID(id), Type: domain.Task, Title: id, Priority: domain.P2, Project: project, Change: change, Creator: you,
	})
	if err != nil {
		t.Fatal(err)
	}
	return item
}

// seed saves an item behind the spy, so that it counts no Save.
func (r *startRig) seed(t *testing.T, id, project, change string) {
	t.Helper()
	if err := r.store.Items().Save(context.Background(), newProjectItem(t, id, project, change)); err != nil {
		t.Fatal(err)
	}
}

func (r *startRig) stored(t *testing.T) []*domain.Item {
	t.Helper()
	all, err := r.store.Items().All(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return all
}

func (r *startRig) itemOf(t *testing.T, run domain.RunID) domain.ItemID {
	t.Helper()
	item, found, err := r.store.Links().ItemOf(context.Background(), run)
	if err != nil || !found {
		t.Fatalf("run %q not linked: found %v, error %v", run, found, err)
	}
	return item
}

// runOrder is an order of workflow w by alice. An empty change leaves the input out.
func runOrder(project, change string, item domain.ItemID) application.RunOrder {
	inputs := map[string]string{"x": "1"}
	if change != "" {
		inputs["change"] = change
	}
	return application.RunOrder{Project: project, Workflow: "w", Inputs: inputs, Item: item, Requester: "alice"}
}

func TestAGivenItemOfTheSameProjectAndChangeIsLinkedAndKeepsTheOperatorDocument(t *testing.T) {
	r := newStartRig(t)
	r.seed(t, "i1", "p1", "c")

	got, err := r.svc.StartRunFor(context.Background(), runOrder("p1", "c", "i1"))

	if err != nil || got.Run.ID != "run-1" || got.Item != "i1" || got.ItemCreated {
		t.Fatalf("started %+v, error %v", got, err)
	}
	if !bytes.Equal(got.Run.Document, []byte(`{"id":"run-1","state":"queued"}`)) {
		t.Errorf("document %s", got.Run.Document)
	}
	if item := r.itemOf(t, "run-1"); item != "i1" {
		t.Errorf("linked item %q", item)
	}
}

func TestAGivenItemWithoutProjectOrChangeAdoptsThemAndTheNextOrderWithoutItemFindsIt(t *testing.T) {
	ctx := context.Background()
	r := newStartRig(t)
	r.seed(t, "i1", "", "")

	got, err := r.svc.StartRunFor(ctx, runOrder("p1", "c", "i1"))
	if err != nil || got.Item != "i1" || r.itemOf(t, "run-1") != "i1" {
		t.Fatalf("started %+v, error %v", got, err)
	}
	item, _, _ := r.store.Items().Find(ctx, "i1")
	if item.Project() != "p1" || item.Change() != "c" {
		t.Errorf("project %q, change %q", item.Project(), item.Change())
	}

	again, err := r.svc.StartRunFor(ctx, runOrder("p1", "c", ""))
	if err != nil || again.Item != "i1" || again.ItemCreated || len(r.stored(t)) != 1 {
		t.Errorf("second order %+v, error %v, items %d", again, err, len(r.stored(t)))
	}
}

func TestAGivenItemWithoutChangeStaysWithoutChangeAndIsNotSavedWhenTheOrderHasNoChange(t *testing.T) {
	ctx := context.Background()
	r := newStartRig(t)
	r.seed(t, "i1", "p1", "")

	got, err := r.svc.StartRunFor(ctx, runOrder("p1", "", "i1"))

	if err != nil || got.Item != "i1" || r.itemOf(t, "run-1") != "i1" {
		t.Fatalf("started %+v, error %v", got, err)
	}
	if item, _, _ := r.store.Items().Find(ctx, "i1"); item.Change() != "" {
		t.Errorf("change %q", item.Change())
	}
	if n := r.items.saveCount(); n != 0 {
		t.Errorf("saves %d", n)
	}
}

func TestAGivenItemOfAnotherProjectOrChangeStartsNoRun(t *testing.T) {
	cases := []struct {
		name, itemProject, itemChange, project, change string
	}{
		{"another project", "p1", "", "p2", ""},
		{"another change", "", "c", "p1", "d"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			r := newStartRig(t)
			r.seed(t, "i1", c.itemProject, c.itemChange)

			_, err := r.svc.StartRunFor(context.Background(), runOrder(c.project, c.change, "i1"))

			var mismatch *application.ItemMismatchError
			if !errors.As(err, &mismatch) || mismatch.Item != "i1" || r.runs.starts() != 0 {
				t.Fatalf("error %v, starts %d", err, r.runs.starts())
			}
		})
	}
}

func TestAnUnknownGivenItemStartsNoRun(t *testing.T) {
	r := newStartRig(t)

	_, err := r.svc.StartRunFor(context.Background(), runOrder("p1", "c", "nope"))

	var missing *application.ItemNotFoundError
	if !errors.As(err, &missing) || missing.ItemID != "nope" || r.runs.starts() != 0 {
		t.Fatalf("error %v, starts %d", err, r.runs.starts())
	}
}

func TestAGivenItemThatGotAnotherProjectMeanwhileCancelsTheRunWithoutSaving(t *testing.T) {
	r := newStartRig(t)
	r.items.find = func(n int, id domain.ItemID) (*domain.Item, bool, error) {
		if n == 1 {
			return newProjectItem(t, string(id), "", ""), true, nil
		}
		return newProjectItem(t, string(id), "p2", ""), true, nil
	}

	_, err := r.svc.StartRunFor(context.Background(), runOrder("p1", "", "i1"))

	var mismatch *application.ItemMismatchError
	if !errors.As(err, &mismatch) || mismatch.Item != "i1" {
		t.Fatalf("error %v", err)
	}
	if got := r.runs.cancellations(); !slices.Equal(got, []domain.RunID{"run-1"}) {
		t.Errorf("cancelled %v", got)
	}
	if n := r.items.saveCount(); n != 0 {
		t.Errorf("saves %d", n)
	}
}

func TestAStorageFailureBeforeTheStartStartsNoRun(t *testing.T) {
	cases := []struct {
		name      string
		order     application.RunOrder
		breakPort func(*spyItems, error)
	}{
		{"find", runOrder("p1", "c", "i1"), func(s *spyItems, e error) {
			s.find = func(int, domain.ItemID) (*domain.Item, bool, error) { return nil, false, e }
		}},
		{"all", runOrder("p1", "c", ""), func(s *spyItems, e error) {
			s.all = func(int) ([]*domain.Item, error) { return nil, e }
		}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			r := newStartRig(t)
			r.seed(t, "i1", "p1", "c")
			down := &fakeFailure{port: c.name}
			c.breakPort(r.items, down)

			_, err := r.svc.StartRunFor(context.Background(), c.order)

			var storage *application.StorageError
			if !errors.As(err, &storage) || !errors.Is(err, down) || r.runs.starts() != 0 {
				t.Fatalf("error %v, starts %d", err, r.runs.starts())
			}
		})
	}
}

func TestAStorageFailureWhileResolvingTheItemCancelsTheRunAndChainsTheFailure(t *testing.T) {
	r := newStartRig(t)
	down := &fakeFailure{port: "all"}
	r.items.all = func(n int) ([]*domain.Item, error) {
		if n == 2 {
			return nil, down
		}
		return r.store.Items().All(context.Background())
	}

	_, err := r.svc.StartRunFor(context.Background(), runOrder("p1", "c", ""))

	var notLinked *application.RunNotLinkedError
	if !errors.As(err, &notLinked) || notLinked.Run != "run-1" || !errors.Is(err, down) {
		t.Fatalf("error %v", err)
	}
	if got := r.runs.cancellations(); !slices.Equal(got, []domain.RunID{"run-1"}) {
		t.Errorf("cancelled %v", got)
	}
}

func TestTheItemOfTheProjectForTheChangeIsLinkedAndNoItemIsCreated(t *testing.T) {
	r := newStartRig(t)
	r.seed(t, "i1", "p1", "c")

	got, err := r.svc.StartRunFor(context.Background(), runOrder("p1", "c", ""))

	if err != nil || got.Item != "i1" || got.ItemCreated || r.itemOf(t, "run-1") != "i1" || len(r.stored(t)) != 1 {
		t.Fatalf("started %+v, error %v, items %d", got, err, len(r.stored(t)))
	}
}

func TestWithoutItemForTheChangeATaskIsCreatedByTheRequester(t *testing.T) {
	cases := []struct {
		name, requester, creator string
	}{
		{"named requester", "alice", "alice"},
		{"no requester", "", "susan"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			ctx := context.Background()
			r := newStartRig(t)
			order := runOrder("p1", "c", "")
			order.Requester = c.requester

			got, err := r.svc.StartRunFor(ctx, order)

			if err != nil || !got.ItemCreated || got.Item == "" || r.itemOf(t, "run-1") != got.Item {
				t.Fatalf("started %+v, error %v", got, err)
			}
			item, found, _ := r.store.Items().Find(ctx, got.Item)
			if !found {
				t.Fatalf("item %q not stored", got.Item)
			}
			if item.Type() != domain.Task || item.Priority() != domain.P2 || item.Project() != "p1" || item.Change() != "c" ||
				item.Title() != "w c" || item.Description() != "" || item.Creator() != (domain.Creator{Kind: domain.Human, Name: c.creator}) {
				t.Errorf("item: type %s, priority %v, project %q, change %q, title %q, description %q, creator %+v",
					item.Type(), item.Priority(), item.Project(), item.Change(), item.Title(), item.Description(), item.Creator())
			}
		})
	}
}

func TestAnItemOfTheChangeInAnotherProjectOrWithoutProjectIsNotRetained(t *testing.T) {
	cases := []struct {
		name, seedProject, project string
	}{
		{"another project", "p1", "p2"},
		{"no project", "", "p1"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			ctx := context.Background()
			r := newStartRig(t)
			r.seed(t, "i1", c.seedProject, "c")

			got, err := r.svc.StartRunFor(ctx, runOrder(c.project, "c", ""))

			if err != nil || !got.ItemCreated || got.Item == "i1" {
				t.Fatalf("started %+v, error %v", got, err)
			}
			if item, found, _ := r.store.Items().Find(ctx, got.Item); !found || item.Project() != c.project || item.Change() != "c" {
				t.Errorf("created item found %v: %+v", found, item)
			}
		})
	}
}

func TestEachOrderWithoutChangeCreatesItsOwnItem(t *testing.T) {
	ctx := context.Background()
	r := newStartRig(t)

	first, err1 := r.svc.StartRunFor(ctx, runOrder("p1", "", ""))
	second, err2 := r.svc.StartRunFor(ctx, runOrder("p1", "", ""))

	if err1 != nil || err2 != nil || !first.ItemCreated || !second.ItemCreated || first.Item == second.Item {
		t.Fatalf("first %+v (%v), second %+v (%v)", first, err1, second, err2)
	}
	all := r.stored(t)
	if len(all) != 2 {
		t.Fatalf("items %d", len(all))
	}
	for _, item := range all {
		if item.Title() != "w" || item.Change() != "" {
			t.Errorf("item %q: title %q, change %q", item.ID(), item.Title(), item.Change())
		}
	}
}

func TestSeveralItemsOfTheProjectForTheChangeStartNoRunAndAreListedSorted(t *testing.T) {
	r := newStartRig(t)
	r.items.all = func(int) ([]*domain.Item, error) {
		return []*domain.Item{newProjectItem(t, "i2", "p1", "c"), newProjectItem(t, "i1", "p1", "c")}, nil
	}

	_, err := r.svc.StartRunFor(context.Background(), runOrder("p1", "c", ""))

	var ambiguous *application.ItemAmbiguousError
	if !errors.As(err, &ambiguous) || ambiguous.Change != "c" || !slices.Equal(ambiguous.Items, []domain.ItemID{"i1", "i2"}) {
		t.Fatalf("error %v", err)
	}
	if r.runs.starts() != 0 {
		t.Errorf("starts %d", r.runs.starts())
	}
}

func TestARunTheOperatorDidNotStartTouchesNoItem(t *testing.T) {
	cases := []struct {
		name    string
		err     error
		refused bool
	}{
		{"refusal", &fakeRefusal{code: "project_unknown"}, true},
		{"transport failure", &fakeFailure{port: "operator"}, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			r := newStartRig(t)
			r.runs.startErr = c.err

			_, err := r.svc.StartRunFor(context.Background(), runOrder("p1", "c", ""))

			var failed *application.StartFailedError
			if !errors.As(err, &failed) || !errors.Is(err, c.err) {
				t.Fatalf("error %v", err)
			}
			var refusal application.OperatorRefusal
			if refused := errors.As(err, &refusal); refused != c.refused {
				t.Errorf("refusal reachable %v", refused)
			} else if refused {
				if code, _, _ := refusal.Refusal(); code != "project_unknown" {
					t.Errorf("refusal code %q", code)
				}
			}
			if n := len(r.stored(t)); n != 0 {
				t.Errorf("items %d", n)
			}
		})
	}
}

func TestSeveralItemsFoundAfterTheStartCancelTheRunAndChainTheFailedCancellation(t *testing.T) {
	r := newStartRig(t)
	r.runs.cancelErr = &fakeFailure{port: "cancel"}
	r.items.all = func(n int) ([]*domain.Item, error) {
		if n == 2 {
			return []*domain.Item{newProjectItem(t, "i1", "p1", "c"), newProjectItem(t, "i2", "p1", "c")}, nil
		}
		return r.store.Items().All(context.Background())
	}

	_, err := r.svc.StartRunFor(context.Background(), runOrder("p1", "c", ""))

	var ambiguous *application.ItemAmbiguousError
	if !errors.As(err, &ambiguous) || !errors.Is(err, r.runs.cancelErr) {
		t.Fatalf("error %v", err)
	}
	if got := r.runs.cancellations(); !slices.Equal(got, []domain.RunID{"run-1"}) {
		t.Errorf("cancelled %v", got)
	}
	if n := len(r.stored(t)); n != 0 {
		t.Errorf("items %d", n)
	}
}

func TestAFailedLinkCancelsTheRunAndKeepsTheCreatedItem(t *testing.T) {
	r := newStartRig(t)
	linkDown := &fakeFailure{port: "link"}
	r.svc.Links = failingLinks{RunLinks: r.svc.Links, err: linkDown}

	_, err := r.svc.StartRunFor(context.Background(), runOrder("p1", "", ""))

	var notLinked *application.RunNotLinkedError
	if !errors.As(err, &notLinked) || notLinked.Run != "run-1" || !errors.Is(err, linkDown) {
		t.Fatalf("error %v", err)
	}
	if got := r.runs.cancellations(); !slices.Equal(got, []domain.RunID{"run-1"}) {
		t.Errorf("cancelled %v", got)
	}
	if n := len(r.stored(t)); n != 1 {
		t.Errorf("items %d", n)
	}
}

func TestAFailedLinkAndAFailedCancellationAreBothChained(t *testing.T) {
	r := newStartRig(t)
	linkDown := &fakeFailure{port: "link"}
	r.svc.Links = failingLinks{RunLinks: r.svc.Links, err: linkDown}
	r.runs.cancelErr = &fakeFailure{port: "cancel"}

	_, err := r.svc.StartRunFor(context.Background(), runOrder("p1", "", ""))

	var notLinked *application.RunNotLinkedError
	if !errors.As(err, &notLinked) || notLinked.Run != "run-1" || !errors.Is(err, linkDown) || !errors.Is(err, r.runs.cancelErr) {
		t.Fatalf("error %v", err)
	}
}

func TestTwoSimultaneousOrdersForTheSameChangeShareOneCreatedItem(t *testing.T) {
	ctx := context.Background()
	r := newStartRig(t)
	r.items.firstSave, r.items.release = make(chan struct{}), make(chan struct{})
	type result struct {
		started application.StartedRun
		err     error
	}
	results := make(chan result, 2)
	start := func() {
		got, err := r.svc.StartRunFor(ctx, runOrder("p1", "c", ""))
		results <- result{got, err}
	}

	go start()
	select {
	case <-r.items.firstSave:
	case <-time.After(2 * time.Second):
		t.Fatal("the first order never saved an item")
	}
	go start()
	time.Sleep(100 * time.Millisecond)
	if n := r.items.saveCount(); n != 1 {
		t.Errorf("saves while the first one is blocked: %d", n)
	}
	close(r.items.release)

	first, second := <-results, <-results
	if first.err != nil || second.err != nil {
		t.Fatalf("errors %v, %v", first.err, second.err)
	}
	var ofChange []domain.ItemID
	for _, item := range r.stored(t) {
		if item.Change() == "c" {
			ofChange = append(ofChange, item.ID())
		}
	}
	if len(ofChange) != 1 {
		t.Fatalf("items of change c: %v", ofChange)
	}
	runs, _ := r.store.Links().LinksOf(ctx, ofChange[0])
	if len(runs) != 2 || first.started.Item != ofChange[0] || second.started.Item != ofChange[0] {
		t.Errorf("runs of %q: %v; items %q, %q", ofChange[0], runs, first.started.Item, second.started.Item)
	}
}

func TestStartRunForAGivenItemStillCancelsTheRunItCannotLink(t *testing.T) {
	r := newStartRig(t)
	r.seed(t, "a", "", "")
	linkDown := &fakeFailure{port: "link"}
	r.svc.Links = failingLinks{RunLinks: r.svc.Links, err: linkDown}

	_, err := r.svc.StartRun(context.Background(), "a", application.StartSpec{Project: "p", Workflow: "w"})

	var notLinked *application.RunNotLinkedError
	if !errors.As(err, &notLinked) || notLinked.Item != "a" || notLinked.Run != "run-1" || !errors.Is(err, linkDown) {
		t.Fatalf("error %v", err)
	}
	if got := r.runs.cancellations(); !slices.Equal(got, []domain.RunID{"run-1"}) {
		t.Errorf("cancelled %v", got)
	}
}

func TestAQuestionOfARunStartedWithoutItemReachesTheCreatedItem(t *testing.T) {
	ctx := context.Background()
	r := newStartRig(t)
	got, err := r.svc.StartRunFor(ctx, runOrder("p1", "c", ""))
	if err != nil || got.Item == "" {
		t.Fatalf("started %+v, error %v", got, err)
	}

	cmd := deposit("")
	cmd.Run, cmd.State = got.Run.ID, nil
	q, _, err := r.svc.Deposit(ctx, cmd)

	if err != nil || q.Item() != got.Item {
		t.Fatalf("request %v, error %v", q, err)
	}
}

func TestAClosedItemOfTheChangeIsNotRetained(t *testing.T) {
	r := newStartRig(t)
	closed := newProjectItem(t, "i1", "p1", "c")
	if err := closed.Close(time.Date(2026, 11, 25, 10, 0, 0, 0, time.UTC), "test"); err != nil {
		t.Fatal(err)
	}
	r.items.all = func(int) ([]*domain.Item, error) {
		return []*domain.Item{closed, newProjectItem(t, "i2", "p1", "c")}, nil
	}

	ctx := context.Background()
	got, err := r.svc.StartRunFor(ctx, runOrder("p1", "c", ""))

	if err != nil || got.Item != "i2" || got.ItemCreated {
		t.Fatalf("started %+v, error %v", got, err)
	}
	if runs, _ := r.store.Links().LinksOf(ctx, "i2"); len(runs) != 1 || r.items.saves != 0 {
		t.Errorf("runs of i2: %v, item saves %d", runs, r.items.saves)
	}
}
