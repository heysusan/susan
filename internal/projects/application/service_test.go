package application_test

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gplanchat/susan/internal/projects/application"
	"github.com/gplanchat/susan/internal/projects/domain"
	"github.com/gplanchat/susan/internal/projects/infrastructure/memory"
)

var now = time.Date(2026, 11, 2, 9, 0, 0, 0, time.UTC)

type fakeFacts map[domain.ItemID]domain.Evidence

func (f fakeFacts) Facts(_ context.Context, i *domain.Item) (domain.Evidence, error) {
	return f[i.ID()], nil
}

type fakeResumer struct {
	orders []application.ResumeOrder
	err    error
}

func (f *fakeResumer) Resume(_ context.Context, o application.ResumeOrder) error {
	f.orders = append(f.orders, o)
	return f.err
}

type fakeNotifier struct {
	sent []application.Notification
	err  error
}

func (f *fakeNotifier) Notify(_ context.Context, n application.Notification) error {
	f.sent = append(f.sent, n)
	return f.err
}

type env struct {
	svc      *application.Service
	store    *memory.Store
	facts    fakeFacts
	resumer  *fakeResumer
	notifier *fakeNotifier
	now      time.Time
}

func newEnv(t *testing.T) *env {
	t.Helper()
	store := memory.New()
	e := &env{now: now, store: store, facts: fakeFacts{}, resumer: &fakeResumer{}, notifier: &fakeNotifier{}}
	e.svc = &application.Service{
		Items: store.Items(), Requests: store.Requests(), Facts: e.facts, Resumer: e.resumer, Notifier: e.notifier,
		Settings: application.Settings{
			BaseURL: "https://factory.example",
			Delays:  map[domain.RequestKind]time.Duration{domain.Decision: time.Hour, domain.Validation: 24 * time.Hour, domain.FailureTriage: 2 * time.Hour},
		},
		Now: func() time.Time { return e.now },
		Log: slog.New(slog.DiscardHandler),
	}
	e.addItem(t, "a", domain.Task)
	return e
}

func (e *env) addItem(t *testing.T, id string, typ domain.ItemType, blockers ...domain.ItemID) {
	t.Helper()
	item, err := domain.NewItem(domain.ItemSpec{
		ID: domain.ItemID(id), Type: typ, Title: id, Priority: domain.P2, BlockedBy: blockers,
		Creator: domain.Creator{Kind: domain.Human, Name: "gregory"},
	})
	if err != nil {
		t.Fatal(err)
	}
	_ = e.store.Items().Save(context.Background(), item)
}

func deposit(item string) application.DepositCommand {
	return application.DepositCommand{
		Item: domain.ItemID(item), Run: "run-1", QuestionID: "q1", Kind: domain.Decision, Question: "Quelle base ?",
		Options: []string{"sqlite", "postgres"}, ResumeStep: "apply", State: []byte(`{"s":1}`),
	}
}

func TestDepositingARequestPutsTheItemInAwaitingAnswerAndKeepsTheState(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	e.facts["a"] = domain.Evidence{Confirmed: true, Started: true}

	q, created, err := e.svc.Deposit(ctx, deposit("a"))

	if err != nil || !created {
		t.Fatalf("créée %v, erreur %v", created, err)
	}
	if !q.Deadline().Equal(now.Add(time.Hour)) || q.Sequence() != 1 || q.State() != domain.RequestOpen {
		t.Errorf("demande : %+v", q)
	}
	if got, _ := e.svc.Status(ctx, "a"); got.Status != domain.AwaitingAnswer {
		t.Errorf("statut : %s", got.Status)
	}
	if state, found, _ := e.store.States().State(ctx, "run-1"); !found || string(state) != `{"s":1}` {
		t.Errorf("fichier d'état : %q", state)
	}
}

func TestARequestWithoutResumeStepIsRefusedWithAReadableCauseAndStoresNothing(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	c := deposit("a")
	c.ResumeStep = ""

	_, _, err := e.svc.Deposit(ctx, c)

	var invalid *domain.InvalidRequestError
	if !errors.As(err, &invalid) || invalid.Field != "resume_step" {
		t.Fatalf("erreur : %v", err)
	}
	if open, _ := e.store.Requests().Open(ctx); len(open) != 0 {
		t.Errorf("demandes enregistrées : %d", len(open))
	}
	if _, found, _ := e.store.States().State(ctx, "run-1"); found {
		t.Error("fichier d'état enregistré")
	}
}

func TestADepositForAnUnknownItemOrWithoutDelayIsRefused(t *testing.T) {
	e := newEnv(t)
	_, _, err := e.svc.Deposit(context.Background(), deposit("zzz"))
	var missing *application.ItemNotFoundError
	if !errors.As(err, &missing) || missing.ItemID != "zzz" {
		t.Errorf("item inconnu : %v", err)
	}

	delete(e.svc.Settings.Delays, domain.Decision)
	_, _, err = e.svc.Deposit(context.Background(), deposit("a"))
	var noDelay *application.NoDelayError
	if !errors.As(err, &noDelay) || noDelay.Kind != domain.Decision {
		t.Errorf("sans délai : %v", err)
	}
}

func TestTheSecondQuestionOfARunGetsTheNextSequence(t *testing.T) {
	e := newEnv(t)
	_, _, _ = e.svc.Deposit(context.Background(), deposit("a"))
	c := deposit("a")
	c.QuestionID = "q2"

	q, _, err := e.svc.Deposit(context.Background(), c)

	if err != nil || q.Sequence() != 2 {
		t.Fatalf("rang %d, erreur %v", q.Sequence(), err)
	}
}

func TestStatusOfAnEpicAndOfABlockedItem(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	e.addItem(t, "epic", domain.Epic)
	child, _ := domain.NewItem(domain.ItemSpec{ID: "t1", Type: domain.Task, Title: "t1", Priority: domain.P2, Parent: "epic", Creator: domain.Creator{Kind: domain.Human, Name: "g"}})
	_ = e.store.Items().Save(ctx, child)
	e.facts["t1"] = domain.Evidence{PRMerged: true}
	e.addItem(t, "b", domain.Task, "a")

	epic, _ := e.svc.Status(ctx, "epic")
	blocked, _ := e.svc.Status(ctx, "b")

	if epic.Status != domain.Done {
		t.Errorf("Epic : %s", epic.Status)
	}
	if !blocked.Blocked {
		t.Error("l'item bloqué par a n'est pas signalé")
	}
}

func TestTheSameQuestionDepositedTwiceIsRecordedOnce(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	first, created, _ := e.svc.Deposit(ctx, deposit("a")) // by the plugin
	again := deposit("a")
	again.State = []byte(`{"s":2}`)

	second, createdAgain, err := e.svc.Deposit(ctx, again) // by the step output of nexus-collector

	if err != nil || !created || createdAgain {
		t.Fatalf("créée %v puis %v, erreur %v", created, createdAgain, err)
	}
	if second.ID() != first.ID() {
		t.Errorf("deux demandes : %s et %s", first.ID(), second.ID())
	}
	if all, _ := e.store.Requests().ByRun(ctx, "run-1"); len(all) != 1 {
		t.Errorf("demandes du run : %d", len(all))
	}
	if state, _, _ := e.store.States().State(ctx, "run-1"); string(state) != `{"s":1}` {
		t.Errorf("le doublon a remplacé le fichier d'état : %q", state)
	}
}

func TestTwoDifferentRunsMayAskTheSameQuestionId(t *testing.T) {
	e := newEnv(t)
	_, _, _ = e.svc.Deposit(context.Background(), deposit("a"))
	other := deposit("a")
	other.Run = "run-2"

	_, created, err := e.svc.Deposit(context.Background(), other)

	if err != nil || !created {
		t.Fatalf("créée %v, erreur %v", created, err)
	}
}

func TestAnAnswerResumesTheRunWithItsOwnInputAtTheResumeStep(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	first, _, _ := e.svc.Deposit(ctx, deposit("a"))
	c := deposit("a")
	c.QuestionID, c.ResumeStep = "q2", "verify"
	second, _, _ := e.svc.Deposit(ctx, c)

	if err := e.svc.Answer(ctx, first.ID(), "sqlite"); err != nil {
		t.Fatal(err)
	}
	if err := e.svc.Answer(ctx, second.ID(), "oui"); err != nil {
		t.Fatal(err)
	}

	if len(e.resumer.orders) != 2 {
		t.Fatalf("ordres : %v", e.resumer.orders)
	}
	if o := e.resumer.orders[0]; o.Run != "run-1" || o.Step != "apply" || o.Inputs["reponse_1"] != "sqlite" || len(o.Inputs) != 1 {
		t.Errorf("premier ordre : %+v", o)
	}
	if o := e.resumer.orders[1]; o.Step != "verify" || o.Inputs["reponse_2"] != "oui" || len(o.Inputs) != 1 {
		t.Errorf("second ordre : %+v", o)
	}
	if got, _ := e.svc.Status(ctx, "a"); got.Status == domain.AwaitingAnswer {
		t.Errorf("l'item attend encore : %s", got.Status)
	}
}

func TestTheSecondAnswerIsRefusedAndResumesNothing(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	q, _, _ := e.svc.Deposit(ctx, deposit("a"))
	_ = e.svc.Answer(ctx, q.ID(), "sqlite")

	err := e.svc.Answer(ctx, q.ID(), "postgres")

	var already *domain.AlreadyAnsweredError
	if !errors.As(err, &already) {
		t.Fatalf("erreur : %v", err)
	}
	if got, _, _ := e.store.Requests().Find(ctx, q.ID()); got.Response() != "sqlite" || len(e.resumer.orders) != 1 {
		t.Errorf("réponse %q, ordres %d", got.Response(), len(e.resumer.orders))
	}
}

func TestTwoSimultaneousAnswersResumeTheRunOnce(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	q, _, _ := e.svc.Deposit(ctx, deposit("a"))
	var wg sync.WaitGroup
	for _, r := range []string{"sqlite", "postgres"} {
		wg.Add(1)
		go func() { defer wg.Done(); _ = e.svc.Answer(ctx, q.ID(), r) }()
	}
	wg.Wait()

	if len(e.resumer.orders) != 1 {
		t.Fatalf("ordres : %d", len(e.resumer.orders))
	}
}

func TestAnUnknownRequestCannotBeAnswered(t *testing.T) {
	err := newEnv(t).svc.Answer(context.Background(), "nope", "x")

	var missing *application.RequestNotFoundError
	if !errors.As(err, &missing) || missing.RequestID != "nope" {
		t.Fatalf("erreur : %v", err)
	}
}

func TestAFailedResumptionKeepsTheAnswerAndCanBeRetried(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	q, _, _ := e.svc.Deposit(ctx, deposit("a"))
	cause := errors.New("kube injoignable")
	e.resumer.err = cause

	err := e.svc.Answer(ctx, q.ID(), "sqlite")

	var failed *application.ResumeFailedError
	if !errors.As(err, &failed) || failed.RequestID != q.ID() || !errors.Is(err, cause) {
		t.Fatalf("erreur : %v", err)
	}
	e.resumer.err = nil
	if err := e.svc.Resume(ctx, q.ID()); err != nil || len(e.resumer.orders) != 2 {
		t.Fatalf("nouvel essai : %v, ordres %d", err, len(e.resumer.orders))
	}
}

func TestResumingARequestWithoutAnswerIsRefused(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	q, _, _ := e.svc.Deposit(ctx, deposit("a"))

	err := e.svc.Resume(ctx, q.ID())

	var unanswered *application.NotAnsweredError
	if !errors.As(err, &unanswered) || len(e.resumer.orders) != 0 {
		t.Fatalf("erreur : %v", err)
	}
}

func askWith(kind domain.RequestKind, question, recommended string) application.DepositCommand {
	c := deposit("a")
	c.Kind, c.QuestionID, c.Recommended = kind, question, recommended
	return c
}

func TestAReversibleRequestGetsItsRecommendedOptionAtTheDeadline(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	q, _, _ := e.svc.Deposit(ctx, askWith(domain.Decision, "q1", "sqlite"))

	e.now = now.Add(time.Hour - time.Second)
	_ = e.svc.ExpireDue(ctx)
	if len(e.resumer.orders) != 0 {
		t.Fatal("expirée avant l'échéance")
	}
	e.now = now.Add(time.Hour)
	if err := e.svc.ExpireDue(ctx); err != nil {
		t.Fatal(err)
	}

	got, _, _ := e.store.Requests().Find(ctx, q.ID())
	if got.State() != domain.RequestAnswered || got.Response() != "sqlite" {
		t.Errorf("demande : %s %q", got.State(), got.Response())
	}
	if len(e.resumer.orders) != 1 || e.resumer.orders[0].Inputs["reponse_1"] != "sqlite" {
		t.Errorf("ordres : %v", e.resumer.orders)
	}
}

func TestAnIrreversibleRequestStaysOpenAndRaisesOneAlert(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	q, _, _ := e.svc.Deposit(ctx, askWith(domain.Validation, "q1", "sqlite")) // recommended, yet never applied
	e.notifier.sent = nil                                                     // forget the link sent at the deposit
	e.now = now.Add(48 * time.Hour)

	_ = e.svc.ExpireDue(ctx)
	_ = e.svc.ExpireDue(ctx)

	got, _, _ := e.store.Requests().Find(ctx, q.ID())
	if got.State() != domain.RequestOpen || len(e.resumer.orders) != 0 {
		t.Errorf("demande : %s, ordres %d", got.State(), len(e.resumer.orders))
	}
	if len(e.notifier.sent) != 1 || !e.notifier.sent[0].Overdue || e.notifier.sent[0].RequestID != q.ID() {
		t.Errorf("alertes : %+v", e.notifier.sent)
	}
}

func TestADecisionWithoutRecommendedOptionRaisesAnAlertToo(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	_, _, _ = e.svc.Deposit(ctx, askWith(domain.Decision, "q1", ""))
	e.notifier.sent = nil
	e.now = now.Add(2 * time.Hour)

	_ = e.svc.ExpireDue(ctx)

	if len(e.notifier.sent) != 1 || len(e.resumer.orders) != 0 {
		t.Errorf("alertes %d, ordres %d", len(e.notifier.sent), len(e.resumer.orders))
	}
}

func TestAFailedAlertIsTriedAgainAtTheNextPass(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	_, _, _ = e.svc.Deposit(ctx, askWith(domain.Validation, "q1", ""))
	e.notifier.sent = nil
	e.now = now.Add(48 * time.Hour)
	e.notifier.err = errors.New("ntfy injoignable")

	err := e.svc.ExpireDue(ctx)

	var failed *application.NotifyFailedError
	if !errors.As(err, &failed) {
		t.Fatalf("erreur : %v", err)
	}
	e.notifier.err = nil
	_ = e.svc.ExpireDue(ctx)
	if len(e.notifier.sent) != 2 {
		t.Errorf("envois : %d", len(e.notifier.sent))
	}
}

func TestAnAnsweredRequestNeverExpires(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	q, _, _ := e.svc.Deposit(ctx, askWith(domain.Decision, "q1", "sqlite"))
	_ = e.svc.Answer(ctx, q.ID(), "postgres")
	e.now = now.Add(24 * time.Hour)

	_ = e.svc.ExpireDue(ctx)

	if got, _, _ := e.store.Requests().Find(ctx, q.ID()); got.Response() != "postgres" || len(e.resumer.orders) != 1 {
		t.Errorf("réponse %q, ordres %d", got.Response(), len(e.resumer.orders))
	}
}

func TestTheDepositSendsTheLinkToTheRequest(t *testing.T) {
	e := newEnv(t)

	q, _, _ := e.svc.Deposit(context.Background(), deposit("a"))

	if len(e.notifier.sent) != 1 {
		t.Fatalf("envois : %d", len(e.notifier.sent))
	}
	n := e.notifier.sent[0]
	if n.RequestID != q.ID() || n.Kind != domain.Decision || n.Question != "Quelle base ?" || n.Overdue || n.Link != "https://factory.example/requests?request=run-1%2Fq1" {
		t.Errorf("notification : %+v", n)
	}
}

func TestADuplicateDepositSendsNoSecondLink(t *testing.T) {
	e := newEnv(t)
	_, _, _ = e.svc.Deposit(context.Background(), deposit("a"))
	_, _, _ = e.svc.Deposit(context.Background(), deposit("a"))

	if len(e.notifier.sent) != 1 {
		t.Fatalf("envois : %d", len(e.notifier.sent))
	}
}

func TestAFailedNotificationLeavesTheRequestOpenAndIsLogged(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	e.notifier.err = errors.New("ntfy injoignable")
	var logs bytes.Buffer
	e.svc.Log = slog.New(slog.NewTextHandler(&logs, nil))

	q, created, err := e.svc.Deposit(ctx, deposit("a"))

	if err != nil || !created {
		t.Fatalf("créée %v, erreur %v", created, err)
	}
	if got, _, _ := e.store.Requests().Find(ctx, q.ID()); got == nil || got.State() != domain.RequestOpen {
		t.Error("la demande n'est pas ouverte")
	}
	if !strings.Contains(logs.String(), "notification not sent") {
		t.Errorf("journal : %q", logs.String())
	}
}

func TestAnUnknownKindIsRefusedAsSuchBeforeAnyDelayLookup(t *testing.T) {
	e := newEnv(t)
	c := deposit("a")
	c.Kind = "information"

	_, _, err := e.svc.Deposit(context.Background(), c)

	var kind *domain.UnknownRequestKindError
	if !errors.As(err, &kind) || kind.Value != "information" {
		t.Fatalf("erreur : %v", err)
	}
}

func TestAnswerBeforeTheStateFileArrivesFailsTheResumptionAndLeavesTheRequestRetryable(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	e.svc.States = e.store.States()
	early := deposit("a")
	early.State = nil // the plugin deposits before awf stops: no state yet
	q, _, _ := e.svc.Deposit(ctx, early)

	err := e.svc.Answer(ctx, q.ID(), "sqlite")

	var failed *application.ResumeFailedError
	var missing *application.StateNotReceivedError
	if !errors.As(err, &failed) || !errors.As(err, &missing) || missing.Run != q.Run() {
		t.Fatalf("erreur : %v", err)
	}
	if len(e.resumer.orders) != 0 {
		t.Fatalf("une reprise a été ordonnée sans fichier d'état : %v", e.resumer.orders)
	}
	if got, _, _ := e.svc.Requests.Find(ctx, q.ID()); got.State() != domain.RequestAnswered {
		t.Errorf("la réponse est perdue : %v", got.State())
	}
}

type fakeStarter struct {
	started   []application.StartSpec
	cancelled []domain.RunID
	err       error
	image     string // the image of the stack of the started run
}

func (s *fakeStarter) Start(_ context.Context, spec application.StartSpec) (application.OperatorRun, error) {
	if s.err != nil {
		return application.OperatorRun{}, s.err
	}
	s.started = append(s.started, spec)
	return application.OperatorRun{ID: "run-7", Image: s.image}, nil
}

func (s *fakeStarter) Cancel(_ context.Context, run domain.RunID) error {
	s.cancelled = append(s.cancelled, run)
	return nil
}

// failingLinker keeps the other reads of the links and fails only on Link.
type failingLinker struct{ application.RunLinks }

func (failingLinker) Link(context.Context, domain.RunID, domain.ItemID, domain.RunID, domain.RunKind) error {
	return errors.New("base indisponible")
}

func TestARunStartedForAnItemIsLinkedToItAsItsOwnRootSoItsQuestionsFindTheItem(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	starter := &fakeStarter{}
	e.svc.Runs, e.svc.Links, e.svc.RunItems = starter, e.store.Links(), e.store.Links()

	run, err := e.svc.StartRun(ctx, "a", application.StartSpec{Project: "p", Workflow: "factory/ask", Inputs: map[string]string{"x": "1"}})

	if err != nil || run != "run-7" || len(starter.started) != 1 || starter.started[0].Workflow != "factory/ask" {
		t.Fatalf("run %q, erreur %v, démarrages %+v", run, err, starter.started)
	}
	if item, found, _ := e.store.Links().ItemOf(ctx, "run-7"); !found || item != "a" {
		t.Errorf("item du run : %q (%v)", item, found)
	}
	if root, _, _ := e.store.Links().Root(ctx, "run-7"); root != "run-7" {
		t.Errorf("racine : %q", root)
	}
	// The run deposits without naming the item: the link finds it.
	cmd := deposit("")
	cmd.Run, cmd.State = "run-7", nil
	if q, _, err := e.svc.Deposit(ctx, cmd); err != nil || q.Item() != "a" {
		t.Errorf("dépôt : %v, %v", q, err)
	}
}

func TestAnUnknownItemStartsNoRun(t *testing.T) {
	e := newEnv(t)
	starter := &fakeStarter{}
	e.svc.Runs, e.svc.Links = starter, e.store.Links()

	_, err := e.svc.StartRun(context.Background(), "nope", application.StartSpec{Project: "p", Workflow: "w"})

	var missing *application.ItemNotFoundError
	if !errors.As(err, &missing) || len(starter.started) != 0 {
		t.Fatalf("erreur %v, démarrages %d", err, len(starter.started))
	}
}

func TestARefusedStartKeepsItsCauseAndALinkFailureCancelsTheRun(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	starter := &fakeStarter{err: errors.New("opérateur injoignable")}
	e.svc.Runs, e.svc.Links = starter, e.store.Links()

	_, err := e.svc.StartRun(ctx, "a", application.StartSpec{Project: "p", Workflow: "w"})
	var failed *application.StartFailedError
	if !errors.As(err, &failed) || failed.Item != "a" || !errors.Is(err, starter.err) {
		t.Fatalf("refus : %v", err)
	}

	starter.err, e.svc.Links = nil, failingLinker{e.store.Links()}
	_, err = e.svc.StartRun(ctx, "a", application.StartSpec{Project: "p", Workflow: "w"})
	var notLinked *application.RunNotLinkedError
	if !errors.As(err, &notLinked) || notLinked.Run != "run-7" || len(starter.cancelled) != 1 || starter.cancelled[0] != "run-7" {
		t.Fatalf("lien : %v, annulés %v", err, starter.cancelled)
	}
}

func TestItemViewRuns(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	e.addItem(t, "b", domain.Task)
	_ = e.store.Links().Link(ctx, "r1", "a", "r1", domain.WorkRun)
	_ = e.store.Links().Link(ctx, "r2", "a", "r1", domain.WorkRun)
	e.svc.Links = e.store.Links()
	want := map[domain.ItemID][]domain.RunID{"a": {"r1", "r2"}, "b": {}}

	t.Run("ListItems returns the runs of each item in link order", func(t *testing.T) {
		views, err := e.svc.ListItems(ctx, application.ItemFilter{})
		if err != nil || len(views) != 2 {
			t.Fatalf("views %+v, error %v", views, err)
		}
		for _, v := range views {
			if got := v.Runs; got == nil || !slices.Equal(got, want[v.Item.ID()]) {
				t.Errorf("runs of %q: %#v, want %#v", v.Item.ID(), got, want[v.Item.ID()])
			}
		}
	})

	t.Run("GetItem returns the runs of the item in link order", func(t *testing.T) {
		for id, runs := range want {
			v, _, err := e.svc.GetItem(ctx, id)
			if err != nil || v.Runs == nil || !slices.Equal(v.Runs, runs) {
				t.Errorf("runs of %q: %#v (error %v), want %#v", id, v.Runs, err, runs)
			}
		}
	})

	t.Run("GetItem returns an empty list without links", func(t *testing.T) {
		e.svc.Links = nil
		v, _, err := e.svc.GetItem(ctx, "a")
		if err != nil || v.Runs == nil || len(v.Runs) != 0 {
			t.Errorf("runs: %#v (error %v), want an empty list", v.Runs, err)
		}
	})
}

// The confirmation validates the change in the repository of the item, whatever the project: a registered project by its
// repository, a repository of the forge by itself.
func TestConfirmValidatesInTheRepositoryOfTheItem(t *testing.T) {
	ctx := context.Background()
	itemOf := func(t *testing.T, r *itemRig, project string) domain.ItemID {
		t.Helper()
		n := task("t")
		n.Project = project
		created, err := r.svc.CreateItem(ctx, n, you)
		if err != nil {
			t.Fatalf("create: %v", err)
		}
		return created.Item.ID()
	}
	withDirectory := func(t *testing.T, r *itemRig) {
		t.Helper()
		source := &memorySource{projects: []application.ProjectRepository{{Project: "park", Repository: "gplanchat/park-app"}}}
		r.svc.Directory = &application.ProjectDirectory{Source: source, Log: slog.New(slog.DiscardHandler)}
		if err := r.svc.Directory.Refresh(ctx); err != nil {
			t.Fatal(err)
		}
	}

	for _, tc := range []struct{ name, project, repository string }{
		{"a registered project is validated in its repository", "park", "gplanchat/park-app"},
		{"a repository of the forge is validated in itself", "acme/web", "acme/web"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newItemRig(t)
			withDirectory(t, r)
			id := itemOf(t, r, tc.project)

			v, err := r.svc.ConfirmItem(ctx, id, you)

			if err != nil || v.Status != domain.Ready || !slices.Equal(r.validator.repositories, []string{tc.repository}) {
				t.Fatalf("status %s, error %v, repositories %q", v.Status, err, r.validator.repositories)
			}
		})
	}

	t.Run("an item without repository reaches the validator with none", func(t *testing.T) {
		r := newItemRig(t)
		withDirectory(t, r)
		id := itemOf(t, r, "unknown-project")

		v, err := r.svc.ConfirmItem(ctx, id, you)

		if err != nil || v.Status != domain.Ready || !slices.Equal(r.validator.repositories, []string{""}) {
			t.Fatalf("status %s, error %v, repositories %q", v.Status, err, r.validator.repositories)
		}
	})

	t.Run("a repository the validator cannot read is refused, and the item stays in backlog", func(t *testing.T) {
		r := newItemRig(t)
		cause := &application.ChangeRepositoryNotFoundError{Repository: "acme/gone"}
		r.validator.err = cause
		id := itemOf(t, r, "acme/gone")

		_, err := r.svc.ConfirmItem(ctx, id, you)

		var missing *application.NoForgeRepositoryError
		if !errors.As(err, &missing) || missing.Item != id || missing.Project != "acme/gone" || !errors.Is(err, cause) {
			t.Fatalf("error: %v", err)
		}
		var storage *application.StorageError
		if errors.As(err, &storage) {
			t.Errorf("a missing repository is not a failed port: %v", err)
		}
		if v, _ := r.svc.Status(ctx, id); v.Status != domain.Backlog {
			t.Errorf("status: %s", v.Status)
		}
	})

	t.Run("an invalid change is refused in any repository", func(t *testing.T) {
		r := newItemRig(t)
		r.validator.valid = map[string]bool{}
		id := itemOf(t, r, "acme/web")

		_, err := r.svc.ConfirmItem(ctx, id, you)

		var invalid *domain.InvalidChangeError
		if !errors.As(err, &invalid) || !slices.Equal(r.validator.repositories, []string{"acme/web"}) {
			t.Fatalf("error %v, repositories %q", err, r.validator.repositories)
		}
	})
}

// fakeProgress is a ChangeProgressReader that records its calls. read decides the answer; nil answers known progress.
type fakeProgress struct {
	mu      sync.Mutex
	calls   []application.ChangeRef
	ctxErrs []error
	retains [][]application.ChangeRef
	read    func(ctx context.Context) (application.ChangeProgress, error)
}

var knownProgress = application.ChangeProgress{
	Known: true, DraftingBranch: true, Accepted: application.PlaceBranch, Archived: application.PlaceNone,
	Tasks: &application.TaskCount{Done: 0, Total: 12},
}

func (f *fakeProgress) Progress(ctx context.Context, project, change string) (application.ChangeProgress, error) {
	f.mu.Lock()
	f.calls = append(f.calls, application.ChangeRef{Project: project, Change: change})
	f.ctxErrs = append(f.ctxErrs, ctx.Err())
	read := f.read
	f.mu.Unlock()
	if read != nil {
		return read(ctx)
	}
	return knownProgress, nil
}

func (f *fakeProgress) Retain(keep []application.ChangeRef) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.retains = append(f.retains, slices.Clone(keep))
}

func (f *fakeProgress) callsOf(change string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for _, c := range f.calls {
		if c.Change == change {
			n++
		}
	}
	return n
}

// newProgressEnv holds a (no project, no change, from newEnv), b (change, no project), c (project, no change), and s1 and
// s2 of project susan with changes export-csv and import-xml.
func newProgressEnv(t *testing.T) (*env, *fakeProgress) {
	t.Helper()
	e := newEnv(t)
	for _, spec := range []domain.ItemSpec{
		{ID: "b", Change: "orphan-change"},
		{ID: "c", Project: "susan"},
		{ID: "s1", Project: "susan", Change: "export-csv"},
		{ID: "s2", Project: "susan", Change: "import-xml"},
	} {
		spec.Type, spec.Title, spec.Priority = domain.Task, string(spec.ID), domain.P2
		spec.Creator = domain.Creator{Kind: domain.Human, Name: "gregory"}
		item, err := domain.NewItem(spec)
		if err != nil {
			t.Fatal(err)
		}
		if err := e.store.Items().Save(context.Background(), item); err != nil {
			t.Fatal(err)
		}
	}
	reader := &fakeProgress{}
	e.svc.Progress = reader
	return e, reader
}

func viewsByID(t *testing.T, views []application.ItemView) map[domain.ItemID]application.ItemView {
	t.Helper()
	out := map[domain.ItemID]application.ItemView{}
	for _, v := range views {
		out[v.Item.ID()] = v
	}
	return out
}

func TestItemViewProgress(t *testing.T) {
	ctx := context.Background()

	t.Run("an item with a project and a change gets the progress of the reader through ListItems, one read per item", func(t *testing.T) {
		e, reader := newProgressEnv(t)

		views, err := e.svc.ListItems(ctx, application.ItemFilter{})

		if err != nil {
			t.Fatalf("error: %v", err)
		}
		v := viewsByID(t, views)["s1"]
		if v.Progress == nil || !v.Progress.Known || v.Progress.Tasks == nil || *v.Progress.Tasks != *knownProgress.Tasks ||
			v.Progress.Accepted != application.PlaceBranch {
			t.Errorf("progress of s1: %+v, want %+v", v.Progress, knownProgress)
		}
		if got := reader.callsOf("export-csv"); got != 1 {
			t.Errorf("reads of export-csv: %d, want 1", got)
		}
		if got := reader.callsOf("import-xml"); got != 1 {
			t.Errorf("reads of import-xml: %d, want 1", got)
		}
		if !slices.Contains(reader.calls, application.ChangeRef{Project: "susan", Change: "export-csv"}) {
			t.Errorf("calls: %+v, want susan/export-csv", reader.calls)
		}
	})

	t.Run("an item with a project and a change gets the progress of the reader through GetItem", func(t *testing.T) {
		e, reader := newProgressEnv(t)

		v, _, err := e.svc.GetItem(ctx, "s1")

		if err != nil || v.Progress == nil || !v.Progress.Known || v.Progress.Tasks == nil || v.Progress.Tasks.Total != 12 {
			t.Fatalf("progress %+v, error %v", v.Progress, err)
		}
		if len(reader.calls) != 1 || reader.calls[0] != (application.ChangeRef{Project: "susan", Change: "export-csv"}) {
			t.Errorf("calls: %+v, want one read of susan/export-csv", reader.calls)
		}
	})

	t.Run("an item without project or without change has no progress and no read", func(t *testing.T) {
		e, reader := newProgressEnv(t)

		views, err := e.svc.ListItems(ctx, application.ItemFilter{})
		if err != nil {
			t.Fatalf("error: %v", err)
		}
		byID := viewsByID(t, views)
		for _, id := range []domain.ItemID{"a", "b", "c"} {
			if byID[id].Progress != nil {
				t.Errorf("progress of %q: %+v, want nil", id, byID[id].Progress)
			}
			v, _, err := e.svc.GetItem(ctx, id)
			if err != nil || v.Progress != nil {
				t.Errorf("GetItem %q: progress %+v, error %v, want nil", id, v.Progress, err)
			}
		}
		if got := reader.callsOf("orphan-change"); got != 0 {
			t.Errorf("reads of the change without project: %d, want 0", got)
		}
		for _, c := range reader.calls {
			if c.Change == "" || c.Project == "" {
				t.Errorf("read of %+v, want none", c)
			}
		}
	})

	t.Run("a failed read gives an unknown progress with the reason forge-unavailable", func(t *testing.T) {
		e, reader := newProgressEnv(t)
		reader.read = func(context.Context) (application.ChangeProgress, error) {
			return application.ChangeProgress{}, errors.New("forge down")
		}

		views, err := e.svc.ListItems(ctx, application.ItemFilter{})
		if err != nil {
			t.Fatalf("ListItems error: %v", err)
		}
		got, _, err := e.svc.GetItem(ctx, "s2")
		if err != nil {
			t.Fatalf("GetItem error: %v", err)
		}
		for _, p := range []*application.ChangeProgress{viewsByID(t, views)["s1"].Progress, got.Progress} {
			if p == nil || p.Known || p.Reason != application.ForgeUnavailable {
				t.Errorf("progress: %+v, want unknown with %q", p, application.ForgeUnavailable)
			}
		}
	})

	t.Run("a failed read logs the root cause of the error, not only its envelope", func(t *testing.T) {
		e, reader := newProgressEnv(t)
		var logs bytes.Buffer
		e.svc.Log = slog.New(slog.NewTextHandler(&logs, nil))
		reader.read = func(context.Context) (application.ChangeProgress, error) {
			return application.ChangeProgress{}, &envelopeError{err: errors.New("forge timed out")}
		}

		if _, _, err := e.svc.GetItem(ctx, "s2"); err != nil {
			t.Fatalf("GetItem error: %v", err)
		}
		if !strings.Contains(logs.String(), `root="forge timed out"`) {
			t.Errorf("log %q, want the root cause", logs.String())
		}
	})

	t.Run("a read that misses the deadline gives an unknown progress and ListItems returns", func(t *testing.T) {
		e, reader := newProgressEnv(t)
		reader.read = func(ctx context.Context) (application.ChangeProgress, error) {
			select {
			case <-ctx.Done():
				return application.ChangeProgress{}, ctx.Err()
			case <-time.After(10 * time.Second): // ponytail: keeps a missing deadline from hanging the suite
				return knownProgress, nil
			}
		}
		start := time.Now()

		views, err := e.svc.ListItems(ctx, application.ItemFilter{})

		if err != nil {
			t.Fatalf("error: %v", err)
		}
		if elapsed := time.Since(start); elapsed > 7*time.Second {
			t.Errorf("ListItems took %s, want the 5 s deadline", elapsed)
		}
		byID := viewsByID(t, views)
		for _, id := range []domain.ItemID{"s1", "s2"} {
			if p := byID[id].Progress; p == nil || p.Known || p.Reason != application.ForgeUnavailable {
				t.Errorf("progress of %q: %+v, want unknown with %q", id, p, application.ForgeUnavailable)
			}
		}
	})

	t.Run("a request context cancelled before the read does not cancel the context of the read", func(t *testing.T) {
		e, reader := newProgressEnv(t)
		cancelled, cancel := context.WithCancel(ctx)
		cancel()

		views, err := e.svc.ListItems(cancelled, application.ItemFilter{})

		if err != nil {
			t.Fatalf("error: %v", err)
		}
		if len(reader.ctxErrs) == 0 {
			t.Fatal("no read, want the reads of s1 and s2")
		}
		for i, ctxErr := range reader.ctxErrs {
			if ctxErr != nil {
				t.Errorf("context of read %+v: %v, want not cancelled", reader.calls[i], ctxErr)
			}
		}
		if p := viewsByID(t, views)["s1"].Progress; p == nil || !p.Known {
			t.Errorf("progress of s1: %+v, want known", p)
		}
	})

	t.Run("ListItems without filter retains the listed changes", func(t *testing.T) {
		e, reader := newProgressEnv(t)

		if _, err := e.svc.ListItems(ctx, application.ItemFilter{}); err != nil {
			t.Fatalf("error: %v", err)
		}

		if len(reader.retains) != 1 {
			t.Fatalf("Retain calls: %+v, want 1", reader.retains)
		}
		got := slices.Clone(reader.retains[0])
		slices.SortFunc(got, func(x, y application.ChangeRef) int { return strings.Compare(x.Change, y.Change) })
		want := []application.ChangeRef{{Project: "susan", Change: "export-csv"}, {Project: "susan", Change: "import-xml"}}
		if !slices.Equal(got, want) {
			t.Errorf("retained: %+v, want %+v", got, want)
		}
	})

	t.Run("ListItems with a type filter does not retain", func(t *testing.T) {
		e, reader := newProgressEnv(t)

		if _, err := e.svc.ListItems(ctx, application.ItemFilter{Type: domain.Task}); err != nil {
			t.Fatalf("error: %v", err)
		}

		if len(reader.retains) != 0 {
			t.Errorf("Retain calls: %+v, want none", reader.retains)
		}
	})

	t.Run("without reader every item has no progress", func(t *testing.T) {
		e, _ := newProgressEnv(t)
		e.svc.Progress = nil

		views, err := e.svc.ListItems(ctx, application.ItemFilter{})
		if err != nil {
			t.Fatalf("error: %v", err)
		}
		for _, v := range views {
			if v.Progress != nil {
				t.Errorf("progress of %q: %+v, want nil", v.Item.ID(), v.Progress)
			}
		}
		if v, _, err := e.svc.GetItem(ctx, "s1"); err != nil || v.Progress != nil {
			t.Errorf("GetItem s1: progress %+v, error %v, want nil", v.Progress, err)
		}
	})
}

// fakeActivity answers Active with active or err, and records the runs it was asked about.
type fakeActivity struct {
	active bool
	err    error
	asked  []domain.RunID
}

func (f *fakeActivity) Active(_ context.Context, run domain.RunID) (bool, error) {
	f.asked = append(f.asked, run)
	return f.active, f.err
}

func TestStartRunActive(t *testing.T) {
	ctx := context.Background()
	spec := application.StartSpec{Project: "p", Workflow: "flow-apply"}
	// setup gives item "a" two linked runs, r1 then r2, and item "b" none.
	setup := func(t *testing.T, activity *fakeActivity) (*env, *fakeStarter) {
		t.Helper()
		e := newEnv(t)
		e.addItem(t, "b", domain.Task)
		_ = e.store.Links().Link(ctx, "r1", "a", "r1", domain.WorkRun)
		_ = e.store.Links().Link(ctx, "r2", "a", "r2", domain.WorkRun)
		starter := &fakeStarter{}
		e.svc.Runs, e.svc.Links = starter, e.store.Links()
		if activity != nil {
			e.svc.Activity = activity
		}
		return e, starter
	}

	t.Run("an active last run gives a RunActiveError and starts no run", func(t *testing.T) {
		activity := &fakeActivity{active: true}
		e, starter := setup(t, activity)

		_, err := e.svc.StartRun(ctx, "a", spec)

		active, ok := errors.AsType[*application.RunActiveError](err)
		if !ok || active.Item != "a" || active.Run != "r2" {
			t.Fatalf("error %v, want a RunActiveError for item a and run r2", err)
		}
		if len(starter.started) != 0 {
			t.Errorf("starts: %+v, want none", starter.started)
		}
		if !slices.Equal(activity.asked, []domain.RunID{"r2"}) {
			t.Errorf("runs asked: %v, want [r2]", activity.asked)
		}
	})

	t.Run("an ended last run lets the run start", func(t *testing.T) {
		activity := &fakeActivity{active: false}
		e, starter := setup(t, activity)

		run, err := e.svc.StartRun(ctx, "a", spec)

		if err != nil || run != "run-7" || len(starter.started) != 1 {
			t.Fatalf("run %q, error %v, starts %d", run, err, len(starter.started))
		}
		if !slices.Equal(activity.asked, []domain.RunID{"r2"}) {
			t.Errorf("runs asked: %v, want [r2]", activity.asked)
		}
	})

	t.Run("an item without a linked run makes no call to the activity", func(t *testing.T) {
		activity := &fakeActivity{active: true}
		e, starter := setup(t, activity)

		run, err := e.svc.StartRun(ctx, "b", spec)

		if err != nil || run != "run-7" || len(starter.started) != 1 {
			t.Fatalf("run %q, error %v, starts %d", run, err, len(starter.started))
		}
		if len(activity.asked) != 0 {
			t.Errorf("runs asked: %v, want none", activity.asked)
		}
	})

	t.Run("a failing activity gives a RunStateUnreadError with its cause and starts no run", func(t *testing.T) {
		cause := errors.New("operator unreachable")
		e, starter := setup(t, &fakeActivity{err: cause})

		_, err := e.svc.StartRun(ctx, "a", spec)

		unread, ok := errors.AsType[*application.RunStateUnreadError](err)
		if !ok || unread.Run != "r2" || unread.Unwrap() != cause {
			t.Fatalf("error %v, want a RunStateUnreadError for run r2 wrapping the cause", err)
		}
		if len(starter.started) != 0 {
			t.Errorf("starts: %+v, want none", starter.started)
		}
	})

	t.Run("a nil Activity starts the run", func(t *testing.T) {
		e, starter := setup(t, nil)

		run, err := e.svc.StartRun(ctx, "a", spec)

		if err != nil || run != "run-7" || len(starter.started) != 1 {
			t.Fatalf("run %q, error %v, starts %d", run, err, len(starter.started))
		}
	})
}

// envelopeError wraps a cause behind a message that does not repeat it, as the readers of the forge do.
type envelopeError struct{ err error }

func (*envelopeError) Error() string   { return "The progress could not be read: see the cause." }
func (e *envelopeError) Unwrap() error { return e.err }
