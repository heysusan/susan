package wiring_test

import (
	"bytes"
	"context"
	"errors"
	"os"
	"strconv"
	"testing"
	"time"

	"github.com/gplanchat/susan/cmd/nexus-dashboard/wiring"
	projapp "github.com/gplanchat/susan/internal/projects/application"
	projdomain "github.com/gplanchat/susan/internal/projects/domain"
	"github.com/gplanchat/susan/internal/projects/infrastructure/memory"
	"github.com/gplanchat/susan/internal/projects/ui/httpapi"
)

var now = time.Date(2026, 11, 1, 9, 0, 0, 0, time.UTC)

type fakeOp struct {
	runs      map[string]wiring.RunInfo
	resumed   []wiring.ResumeRequest
	submitted []wiring.SubmitRequest
	cancelled []string
	err       error
	document  []byte   // the body of the 201 answer that Submit gives back, as the client reads it
	reads     []string // the runs read through Run, in call order
	runErr    error    // when set, Run fails with it
}

func newOp() *fakeOp { return &fakeOp{runs: map[string]wiring.RunInfo{}} }

func (o *fakeOp) add(id, project, workflow, state string) {
	o.runs[id] = wiring.RunInfo{ID: id, Project: project, Workflow: workflow, State: state}
}

func (o *fakeOp) Run(_ context.Context, id string) (wiring.RunInfo, bool, error) {
	o.reads = append(o.reads, id)
	if o.runErr != nil {
		return wiring.RunInfo{}, false, o.runErr
	}
	info, ok := o.runs[id]
	return info, ok, nil
}

func (o *fakeOp) Resume(_ context.Context, req wiring.ResumeRequest) (wiring.RunInfo, error) {
	if o.err != nil {
		return wiring.RunInfo{}, o.err
	}
	o.resumed = append(o.resumed, req)
	id := "run-" + strconv.Itoa(len(o.runs)+1)
	o.add(id, req.Project, req.Workflow, "starting")
	return o.runs[id], nil
}

func (o *fakeOp) Submit(_ context.Context, req wiring.SubmitRequest) (wiring.RunInfo, error) {
	if o.err != nil {
		return wiring.RunInfo{}, o.err
	}
	o.submitted = append(o.submitted, req)
	id := "run-" + strconv.Itoa(len(o.runs)+1)
	o.add(id, req.Project, req.Workflow, "queued")
	info := o.runs[id]
	info.Document = o.document
	return info, nil
}

func (o *fakeOp) Cancel(_ context.Context, id string) error {
	o.cancelled = append(o.cancelled, id)
	return nil
}

type tokens map[string]string

func (t tokens) Valid(run, presented string) bool { return t[run] != "" && t[run] == presented }

func TestARunSpeaksWithItsOwnTokenOnly(t *testing.T) {
	auth := wiring.Auth{Tokens: tokens{"run-1": "a", "run-2": "b"}}

	if !auth.Valid("run-1", "a") || auth.Valid("run-1", "b") || auth.Valid("run-3", "") {
		t.Error("le jeton d'un run ne vaut que pour lui")
	}
}

func TestAUsageForAnUnknownRunIsNotFound(t *testing.T) {
	op := newOp()
	relay := wiring.Relay{Op: op}

	if found, err := relay.Usage(context.Background(), "nope", httpapi.RunUsage{}); found || err != nil {
		t.Errorf("jetons : %v, %v", found, err)
	}
}

func TestTheUsageOfThePluginIsAcknowledgedWithoutBeingRecordedTwice(t *testing.T) {
	op := newOp()
	op.add("run-1", "p", "w", "running")

	found, err := wiring.Relay{Op: op}.Usage(context.Background(), "run-1", httpapi.RunUsage{Step: "green", TotalTokens: 10})

	if err != nil || !found {
		t.Fatalf("trouvé %v, erreur %v", found, err)
	}
}

func linked(t *testing.T) (*memory.Store, *fakeOp) {
	t.Helper()
	store, op := memory.New(), newOp()
	op.add("run-1", "p", "factory/ask", "failed")
	if err := store.Links().Link(context.Background(), "run-1", "item-1", "run-1", projdomain.WorkRun); err != nil {
		t.Fatal(err)
	}
	return store, op
}

func item(t *testing.T, id string) *projdomain.Item {
	t.Helper()
	i, err := projdomain.NewItem(projdomain.ItemSpec{ID: projdomain.ItemID(id), Type: projdomain.Task, Title: id, Priority: projdomain.P2, Creator: projdomain.Creator{Kind: projdomain.Human, Name: "gregory"}})
	if err != nil {
		t.Fatal(err)
	}
	return i
}

func TestAnItemHasStartedOnceOneOfItsRunsLeftTheQueue(t *testing.T) {
	store, op := linked(t)
	facts := wiring.Facts{Links: store.Links(), Op: op}

	started, err := facts.Facts(context.Background(), item(t, "item-1"))
	if err != nil || !started.Started {
		t.Fatalf("run terminé : %+v, %v", started, err)
	}
	op.add("run-5", "p", "w", "queued")
	_ = store.Links().Link(context.Background(), "run-5", "item-2", "run-5", projdomain.WorkRun)
	if got, _ := facts.Facts(context.Background(), item(t, "item-2")); got.Started {
		t.Error("un run en file compte comme démarré")
	}
	if got, _ := facts.Facts(context.Background(), item(t, "item-3")); got.Started {
		t.Error("un item sans run compte comme démarré")
	}
}

var errOperatorDown = errors.New("operator unavailable")

// factsRun is a run linked to item-1: its kind on the link, its workflow and state at the operator. missing leaves it out of
// the operator.
type factsRun struct {
	id              string
	kind            projdomain.RunKind
	workflow, state string
	missing         bool
	cause           string // the cause of its cancellation at the operator
}

// factsOf links the runs to item-1, each its own root, and computes the facts of item-1.
func factsOf(t *testing.T, op *fakeOp, runs []factsRun) (projdomain.Evidence, error) {
	t.Helper()
	store := memory.New()
	for _, r := range runs {
		if !r.missing {
			op.add(r.id, "p", r.workflow, r.state)
			info := op.runs[r.id]
			info.CancelCause = r.cause
			op.runs[r.id] = info
		}
		if err := store.Links().Link(context.Background(), projdomain.RunID(r.id), "item-1", projdomain.RunID(r.id), r.kind); err != nil {
			t.Fatal(err)
		}
	}
	return wiring.Facts{Links: store.Links(), Op: op}.Facts(context.Background(), item(t, "item-1"))
}

// Spec project-items, requirement "Drafting run does not start an item": only the links of kind work count, read at the
// operator; a drafting link is skipped without asking the operator.
func TestFactsCountsWorkRunsOnly(t *testing.T) {
	t.Run("change drafted for an idea: a running drafting link does not start the item and the operator is not called", func(t *testing.T) {
		op := newOp()

		got, err := factsOf(t, op, []factsRun{{id: "r1", kind: projdomain.DraftingRun, workflow: "openspec-tdd/flow-update", state: "running"}})

		if err != nil || got.Started {
			t.Errorf("Started = %v, want false (err %v)", got.Started, err)
		}
		if len(op.reads) != 0 {
			t.Errorf("operator reads = %v, want none", op.reads)
		}
	})

	cases := []struct {
		name    string
		runs    []factsRun
		started bool
	}{
		{"other workflow: a running work link beside a running drafting link starts the item", []factsRun{
			{id: "r1", kind: projdomain.DraftingRun, workflow: "openspec-tdd/flow-propose", state: "running"},
			{id: "r2", kind: projdomain.WorkRun, workflow: "openspec-tdd/flow-apply", state: "running"},
		}, true},
		{"a queued work link does not start the item", []factsRun{{id: "r1", kind: projdomain.WorkRun, workflow: "openspec-tdd/flow-apply", state: "queued"}}, false},
		{"a work link whose run the operator does not list does not start the item", []factsRun{{id: "r1", kind: projdomain.WorkRun, missing: true}}, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, err := factsOf(t, newOp(), c.runs)

			if err != nil || got.Started != c.started {
				t.Errorf("Started = %v, want %v (err %v)", got.Started, c.started, err)
			}
		})
	}

	t.Run("a work link whose operator call fails returns the error", func(t *testing.T) {
		op := newOp()
		op.runErr = errOperatorDown

		_, err := factsOf(t, op, []factsRun{{id: "r1", kind: projdomain.WorkRun, workflow: "openspec-tdd/flow-apply", state: "running"}})

		if !errors.Is(err, errOperatorDown) {
			t.Errorf("err = %v, want the error of the operator", err)
		}
	})
}

// Spec project-items, requirement "Kind of a link stored before the migration": a link without a kind gets the kind of the
// workflow of its run the first time the operator lists that run; a run the operator does not list counts as a work run and
// leaves the link without a kind; an operator that does not answer fails the computation and leaves the link without a kind.
func TestFactsOldLinks(t *testing.T) {
	cases := []struct {
		name     string
		run      factsRun
		runErr   error
		started  bool
		wantKind projdomain.RunKind
	}{
		{"link stored before the kind: a run of openspec-tdd/flow-propose counts as a drafting run and the link holds drafting", factsRun{id: "r1", workflow: "openspec-tdd/flow-propose", state: "running"}, nil, false, projdomain.DraftingRun},
		{"link stored before the kind: flow-propose without the pack prefix counts as a work run and the link holds work", factsRun{id: "r1", workflow: "flow-propose", state: "running"}, nil, true, projdomain.WorkRun},
		{"old link whose run the operator does not list: the item is started and the link keeps no kind", factsRun{id: "r1", missing: true}, nil, true, ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			store, op := oldLink(t, c.run)
			facts := wiring.Facts{Links: store.Links(), Op: op}

			got, err := facts.Facts(context.Background(), item(t, "item-1"))

			if err != nil || got.Started != c.started {
				t.Errorf("Started = %v, want %v (err %v)", got.Started, c.started, err)
			}
			if kind := kindOf(t, store, "r1"); kind != c.wantKind {
				t.Errorf("kind of the link = %q, want %q", kind, c.wantKind)
			}
		})
	}

	t.Run("link stored before the kind: the next computation does not ask the operator for a classified drafting run", func(t *testing.T) {
		store, op := oldLink(t, factsRun{id: "r1", workflow: "openspec-tdd/flow-propose", state: "running"})
		facts := wiring.Facts{Links: store.Links(), Op: op}
		if _, err := facts.Facts(context.Background(), item(t, "item-1")); err != nil {
			t.Fatal(err)
		}
		op.reads = nil

		got, err := facts.Facts(context.Background(), item(t, "item-1"))

		if err != nil || got.Started {
			t.Errorf("Started = %v, want false (err %v)", got.Started, err)
		}
		if len(op.reads) != 0 {
			t.Errorf("operator reads = %v, want none", op.reads)
		}
	})

	t.Run("old link and an unreachable operator: the computation fails and the link keeps no kind", func(t *testing.T) {
		store, op := oldLink(t, factsRun{id: "r1", workflow: "openspec-tdd/flow-propose", state: "running"})
		op.runErr = errOperatorDown

		_, err := wiring.Facts{Links: store.Links(), Op: op}.Facts(context.Background(), item(t, "item-1"))

		if !errors.Is(err, errOperatorDown) {
			t.Errorf("err = %v, want the error of the operator", err)
		}
		if kind := kindOf(t, store, "r1"); kind != "" {
			t.Errorf("kind of the link = %q, want empty", kind)
		}
	})
}

const (
	applyFlow   = "openspec-tdd/flow-apply"
	proposeFlow = "openspec-tdd/flow-propose"
)

// wantFacts runs the facts of item-1 over runs and compares the mark and Started.
func wantFacts(t *testing.T, runs []factsRun, stopped, started bool) {
	t.Helper()
	got, err := factsOf(t, newOp(), runs)
	if err != nil {
		t.Fatalf("err = %v, want none", err)
	}
	if got.StoppedForBudget != stopped || got.Started != started {
		t.Errorf("StoppedForBudget = %v, Started = %v; want %v, %v", got.StoppedForBudget, got.Started, stopped, started)
	}
}

// Spec project-items, requirement "Item of a run stopped for budget", scenarios "Run of a confirmed item stopped for budget"
// and "Run of an item not confirmed stopped for budget".
func TestFactsStoppedForBudgetLastRun(t *testing.T) {
	wantFacts(t, []factsRun{{id: "r1", kind: projdomain.WorkRun, workflow: applyFlow, state: "cancelled", cause: "budget"}}, true, false)
}

// Scenario "Agent that never confirms": a run cancelled for budget that ends lost keeps the mark.
func TestFactsStoppedForBudgetLostRun(t *testing.T) {
	wantFacts(t, []factsRun{{id: "r1", kind: projdomain.WorkRun, workflow: applyFlow, state: "lost", cause: "budget"}}, true, false)
}

// Scenario "Run cancelled by a person": the status is computed as before, without the mark.
func TestFactsStoppedForBudgetNotForARequestedCancel(t *testing.T) {
	wantFacts(t, []factsRun{{id: "r1", kind: projdomain.WorkRun, workflow: applyFlow, state: "cancelled", cause: "requested"}}, false, true)
}

// Scenario "New run after a change of the cap".
func TestFactsStoppedForBudgetThenANewRun(t *testing.T) {
	wantFacts(t, []factsRun{
		{id: "r1", kind: projdomain.WorkRun, workflow: applyFlow, state: "cancelled", cause: "budget"},
		{id: "r2", kind: projdomain.WorkRun, workflow: applyFlow, state: "running"},
	}, false, true)
}

// Scenario "Earlier run that started".
func TestFactsStoppedForBudgetKeepsAnEarlierStart(t *testing.T) {
	wantFacts(t, []factsRun{
		{id: "r1", kind: projdomain.WorkRun, workflow: applyFlow, state: "completed"},
		{id: "r2", kind: projdomain.WorkRun, workflow: applyFlow, state: "cancelled", cause: "budget"},
	}, true, true)
}

// Scenario "Drafting run after a run stopped for budget".
func TestFactsStoppedForBudgetIgnoresDraftingLinks(t *testing.T) {
	t.Run("a drafting run that left the queue after a run stopped for budget keeps the mark and does not start the item", func(t *testing.T) {
		wantFacts(t, []factsRun{
			{id: "r1", kind: projdomain.WorkRun, workflow: applyFlow, state: "cancelled", cause: "budget"},
			{id: "r2", kind: projdomain.DraftingRun, workflow: proposeFlow, state: "completed"},
		}, true, false)
	})
	t.Run("a drafting run cancelled for budget alone gives no mark and does not start the item", func(t *testing.T) {
		wantFacts(t, []factsRun{{id: "r1", kind: projdomain.DraftingRun, workflow: proposeFlow, state: "cancelled", cause: "budget"}}, false, false)
	})
}

// Scenario "Drafting run after a run stopped for budget", with a link stored before the kind: it is classified as a drafting
// run and ignored.
func TestFactsStoppedForBudgetUnclassifiedLink(t *testing.T) {
	wantFacts(t, []factsRun{
		{id: "r1", kind: projdomain.WorkRun, workflow: applyFlow, state: "cancelled", cause: "budget"},
		{id: "r2", workflow: proposeFlow, state: "running"},
	}, true, false)
}

// Scenario "Earlier run that started", with an old link the operator does not list: it counts as started and never as the
// last run.
func TestFactsStoppedForBudgetLegacyLinkNotFound(t *testing.T) {
	wantFacts(t, []factsRun{
		{id: "r1", missing: true},
		{id: "r2", kind: projdomain.WorkRun, workflow: applyFlow, state: "cancelled", cause: "budget"},
	}, true, true)
}

// oldLink links run to item-1 with an empty kind, as a link stored before the migration, and lists it at the operator unless
// it is missing.
func oldLink(t *testing.T, run factsRun) (*memory.Store, *fakeOp) {
	t.Helper()
	store, op := memory.New(), newOp()
	if !run.missing {
		op.add(run.id, "p", run.workflow, run.state)
	}
	if err := store.Links().Link(context.Background(), projdomain.RunID(run.id), "item-1", projdomain.RunID(run.id), ""); err != nil {
		t.Fatal(err)
	}
	return store, op
}

// kindOf reads the kind of the link of run to item-1.
func kindOf(t *testing.T, store *memory.Store, run projdomain.RunID) projdomain.RunKind {
	t.Helper()
	links, err := store.Links().LinksOf(context.Background(), "item-1")
	if err != nil {
		t.Fatal(err)
	}
	for _, l := range links {
		if l.Run == run {
			return l.Kind
		}
	}
	t.Fatalf("no link of %q in %+v", run, links)
	return ""
}

// Spec project-items, requirements "Drafting run does not start an item" (resumed drafting run) and "Kind of a run link"
// (resumption of a drafting run): the new run is linked with the kind of the root link, or with the kind of the workflow of
// the previous run when the root link has none.
func TestResumerKeepsTheKindOfTheRoot(t *testing.T) {
	cases := []struct {
		name     string
		rootKind projdomain.RunKind
		workflow string
		want     projdomain.RunKind
	}{
		{"resumed drafting run: a drafting root gives a drafting link", projdomain.DraftingRun, "flow-propose", projdomain.DraftingRun},
		{"resumption of a drafting run: a root without kind of openspec-tdd/flow-accept gives a drafting link", "", "openspec-tdd/flow-accept", projdomain.DraftingRun},
		{"resumption of a work run: a work root gives a work link", projdomain.WorkRun, "openspec-tdd/flow-propose", projdomain.WorkRun},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			store, op := memory.New(), newOp()
			op.add("r1", "p", c.workflow, "waiting")
			if err := store.Links().Link(context.Background(), "r1", "item-1", "r1", c.rootKind); err != nil {
				t.Fatal(err)
			}

			if err := (wiring.Resumer{Links: store.Links(), Op: op}).Resume(context.Background(), projapp.ResumeOrder{Run: "r1", Step: "decide", Inputs: map[string]string{"reponse_1": "A"}}); err != nil {
				t.Fatal(err)
			}

			links, err := store.Links().LinksOf(context.Background(), "item-1")
			if err != nil || len(links) != 2 || len(op.resumed) != 1 {
				t.Fatalf("links %+v, err %v, resumptions %+v", links, err, op.resumed)
			}
			if got := links[1].Kind; got != c.want {
				t.Errorf("kind of the resumed run %q = %q, want %q", links[1].Run, got, c.want)
			}
		})
	}
}

func TestAnAnswerResumesTheLastRunOfTheChainInANewRunLinkedToTheSameItemAndRoot(t *testing.T) {
	store, op := linked(t)
	resumer := wiring.Resumer{Links: store.Links(), Op: op}
	order := projapp.ResumeOrder{Run: "run-1", Step: "decide", Inputs: map[string]string{"reponse_1": "A"}}

	if err := resumer.Resume(context.Background(), order); err != nil {
		t.Fatal(err)
	}

	if len(op.resumed) != 1 {
		t.Fatalf("reprises : %d", len(op.resumed))
	}
	req := op.resumed[0]
	if req.Project != "p" || req.Workflow != "factory/ask" || req.Predecessor != "run-1" || req.From != "decide" || req.Inputs["reponse_1"] != "A" {
		t.Errorf("demande : %+v", req)
	}
	if it, _, _ := store.Links().ItemOf(context.Background(), "run-2"); it != "item-1" {
		t.Errorf("item du nouveau run : %q", it)
	}
	if root, _, _ := store.Links().Root(context.Background(), "run-2"); root != "run-1" {
		t.Errorf("racine du nouveau run : %q", root)
	}

	// A second answer resumes the run that asked last, not the first one.
	if err := resumer.Resume(context.Background(), projapp.ResumeOrder{Run: "run-1", Step: "again", Inputs: map[string]string{"reponse_2": "B"}}); err != nil {
		t.Fatal(err)
	}
	if got := op.resumed[1].Predecessor; got != "run-2" {
		t.Errorf("prédécesseur de la seconde reprise : %q", got)
	}
}

func TestAResumeForAnUnlinkedChainFailsWithoutStartingARun(t *testing.T) {
	store, op := memory.New(), newOp()

	err := wiring.Resumer{Links: store.Links(), Op: op}.Resume(context.Background(), projapp.ResumeOrder{Run: "run-1", Step: "decide"})

	var unlinked *wiring.RunNotLinkedError
	if !errors.As(err, &unlinked) || len(op.resumed) != 0 {
		t.Fatalf("erreur %v, reprises %d", err, len(op.resumed))
	}
}

type failingLinks struct{ projapp.RunLinks }

func (failingLinks) Link(context.Context, projdomain.RunID, projdomain.ItemID, projdomain.RunID, projdomain.RunKind) error {
	return errors.New("base indisponible")
}

func TestARunThatCannotBeLinkedIsCancelledAndTheErrorKeepsItsCause(t *testing.T) {
	store, op := linked(t)

	err := wiring.Resumer{Links: failingLinks{store.Links()}, Op: op}.Resume(context.Background(), projapp.ResumeOrder{Run: "run-1", Step: "decide", Inputs: map[string]string{"reponse_1": "A"}})

	var failed *wiring.LinkFailedError
	if !errors.As(err, &failed) || failed.Run != "run-2" || len(op.cancelled) != 1 || op.cancelled[0] != "run-2" {
		t.Fatalf("erreur %v, annulés %v", err, op.cancelled)
	}
}

func TestTheStarterSubmitsTheRunAtTheOperatorAndCancelsIt(t *testing.T) {
	op := newOp()
	starter := wiring.Starter{Op: op}

	run, err := starter.Start(context.Background(), projapp.StartSpec{Project: "p", Workflow: "factory/ask", Inputs: map[string]string{"a": "1"}})
	if err != nil || run.ID != "run-1" || len(op.submitted) != 1 || op.submitted[0].Project != "p" || op.submitted[0].Inputs["a"] != "1" {
		t.Fatalf("run %q, erreur %v, demandes %+v", run.ID, err, op.submitted)
	}
	if err := starter.Cancel(context.Background(), run.ID); err != nil || len(op.cancelled) != 1 || op.cancelled[0] != "run-1" {
		t.Errorf("annulation : %v, %v", err, op.cancelled)
	}
}

// Spec branch-merge « Merge check run in the project image »: a run started with a StackRef reads its stack at that commit
// and gives the image of that stack; without StackRef, the stack is read at the head of the stack branch.
func TestStartAtRef(t *testing.T) {
	stack := &wiring.Stack{Compose: []string{"compose.yaml"}, Repository: wiring.StackRepository{URL: "u", Ref: "m1"}, Image: "localhost:32000/park/runner:3"}

	t.Run("a StackRef reads the stack at that commit and gives its image", func(t *testing.T) {
		op := newOp()
		var calls []string
		run, err := wiring.Starter{Op: op, Stacks: fixedStack{stack: stack, calls: &calls}}.Start(context.Background(),
			projapp.StartSpec{Project: "park", Workflow: "factory/merge-change", StackRef: "m1"})
		if err != nil || len(op.submitted) != 1 || op.submitted[0].Stack != stack {
			t.Fatalf("err = %v, submitted = %+v", err, op.submitted)
		}
		if len(calls) != 1 || calls[0] != "stack at m1" {
			t.Errorf("calls = %v, want one StackAt with m1", calls)
		}
		if run.Image != "localhost:32000/park/runner:3" {
			t.Errorf("Image = %q, want the image of the stack", run.Image)
		}
	})
	t.Run("without StackRef the stack of the branch is read", func(t *testing.T) {
		op := newOp()
		var calls []string
		_, err := wiring.Starter{Op: op, Stacks: fixedStack{stack: stack, calls: &calls}}.Start(context.Background(),
			projapp.StartSpec{Project: "park", Workflow: "factory/apply-change"})
		if err != nil || len(calls) != 1 || calls[0] != "stack" {
			t.Errorf("err = %v, calls = %v, want one Stack", err, calls)
		}
	})
}

// Spec project-items « Item donné » : la réponse 201 de POST /runs porte le run de l'opérateur. Le starter rend au port
// l'identifiant du run et le corps de la réponse 201 de l'opérateur, tel quel.
func TestTheStarterGivesTheIdentifierAndTheDocumentOfTheOperatorRun(t *testing.T) {
	doc, err := os.ReadFile("../../../docs/susan/examples/run.json")
	if err != nil {
		t.Fatal(err)
	}
	op := newOp()
	op.document = doc
	starter := wiring.Starter{Op: op}

	run, err := starter.Start(context.Background(), projapp.StartSpec{Project: "p", Workflow: "factory/apply-change"})

	if err != nil || run.ID != "run-1" {
		t.Fatalf("run %q, erreur %v", run.ID, err)
	}
	if !bytes.Equal(run.Document, doc) {
		t.Errorf("Document = %q, want the body of the operator %q", run.Document, doc)
	}
}

// Spec project-items « One active run per item », design D11: a run listed queued, starting or running is active; any other
// state, or a run the operator does not list, is not; an operator error is returned.
func TestRunActivity(t *testing.T) {
	for _, c := range []struct {
		state string
		want  bool
	}{
		{"queued", true}, {"starting", true}, {"running", true},
		{"completed", false}, {"failed", false}, {"cancelled", false}, {"lost", false},
	} {
		t.Run("a run listed "+c.state+" gives "+strconv.FormatBool(c.want), func(t *testing.T) {
			op := newOp()
			op.add("run-1", "p", "factory/apply-change", c.state)

			active, err := wiring.RunActivity{Op: op}.Active(context.Background(), "run-1")

			if err != nil || active != c.want {
				t.Errorf("Active = %v, %v, want %v, nil", active, err, c.want)
			}
			if len(op.reads) != 1 || op.reads[0] != "run-1" {
				t.Errorf("reads = %v, want [run-1]", op.reads)
			}
		})
	}
	t.Run("a run the operator does not list gives false", func(t *testing.T) {
		op := newOp()

		active, err := wiring.RunActivity{Op: op}.Active(context.Background(), "run-9")

		if err != nil || active {
			t.Errorf("Active = %v, %v, want false, nil", active, err)
		}
		if len(op.reads) != 1 || op.reads[0] != "run-9" {
			t.Errorf("reads = %v, want [run-9]", op.reads)
		}
	})
	t.Run("an operator error is returned", func(t *testing.T) {
		op := newOp()
		op.add("run-1", "p", "factory/apply-change", "running")
		op.runErr = errOperatorDown

		active, err := wiring.RunActivity{Op: op}.Active(context.Background(), "run-1")

		if !errors.Is(err, errOperatorDown) || active {
			t.Errorf("Active = %v, %v, want false and the operator error", active, err)
		}
	})
}

// The status of each card read every run of the item at the operator, one call after the other (3.85 s for an item of 8 runs
// on nexus). The last work run that the operator lists decides: when it left the queue and was not cancelled for budget, no
// other run is read.
func TestFactsReadsOnlyTheLastRunWhenItStarted(t *testing.T) {
	op := newOp()
	runs := []factsRun{}
	for _, id := range []string{"r1", "r2", "r3", "r4", "r5"} {
		runs = append(runs, factsRun{id: id, kind: projdomain.WorkRun, workflow: "openspec-tdd/flow-apply", state: "completed"})
	}

	got, err := factsOf(t, op, runs)

	if err != nil || !got.Started || got.StoppedForBudget {
		t.Fatalf("Started = %v, StoppedForBudget = %v, want true, false (err %v)", got.Started, got.StoppedForBudget, err)
	}
	if len(op.reads) != 1 || op.reads[0] != "r5" {
		t.Errorf("operator reads = %v, want only r5", op.reads)
	}
}

// mergeFacts links run r1 as a merge link of item-1 (change export-csv), records branch and outcome on it when branch is
// set, and computes the facts of item-1. The operator lists r1 in state.
func mergeFacts(t *testing.T, op *fakeOp, state, branch string, outcome projdomain.MergeOutcome) (projdomain.Evidence, error) {
	t.Helper()
	ctx := context.Background()
	store := memory.New()
	op.add("r1", "p", "merge-change", state)
	if err := store.Links().Link(ctx, "r1", "item-1", "r1", projdomain.MergeRun); err != nil {
		t.Fatal(err)
	}
	if branch != "" {
		if err := store.Links().BeginMerge(ctx, "r1", branch, "h1", "", "", 0, projdomain.GateEvent{}); err != nil {
			t.Fatal(err)
		}
		if outcome != "" {
			if _, err := store.Links().RecordMerge(ctx, "r1", projapp.MergeRecord{Outcome: outcome, Commit: "m1"}, projdomain.GateEvent{}); err != nil {
				t.Fatal(err)
			}
		}
	}
	it, err := projdomain.NewItem(projdomain.ItemSpec{ID: "item-1", Type: projdomain.Task, Title: "Export CSV", Priority: projdomain.P2, Change: "export-csv", Creator: projdomain.Creator{Kind: projdomain.Human, Name: "gregory"}})
	if err != nil {
		t.Fatal(err)
	}
	return wiring.Facts{Links: store.Links(), Op: op}.Facts(ctx, it)
}

// Spec project-items, requirements "Merge run kind" and "Recorded merge ends the item" (design D5): a merge link never starts
// the item; only a merged outcome of a build branch of the change (design D6) gives a merged pull request.
func TestFactsMerge(t *testing.T) {
	t.Run("a running merge link does not start the item and the operator is not called", func(t *testing.T) {
		op := newOp()

		got, err := mergeFacts(t, op, "running", "change/export-csv", "")

		if err != nil || got.Started {
			t.Errorf("Started = %v, want false (err %v)", got.Started, err)
		}
		if len(op.reads) != 0 {
			t.Errorf("operator reads = %v, want none", op.reads)
		}
	})

	cases := []struct {
		name     string
		branch   string
		outcome  projdomain.MergeOutcome
		prMerged bool
	}{
		{"forge webhook unreachable: a merged outcome of change/export-csv gives a merged pull request", "change/export-csv", projdomain.MergeMerged, true},
		{"forge webhook unreachable: a merged outcome of the build branch feat/export-csv gives a merged pull request", "feat/export-csv", projdomain.MergeMerged, true},
		{"merge of the archive: a merged outcome of docs/propose-export-csv gives no merged pull request", "docs/propose-export-csv", projdomain.MergeMerged, false},
		{"main moved: a main_moved outcome of change/export-csv gives neither a merged pull request nor a start", "change/export-csv", projdomain.MergeMainMoved, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, err := mergeFacts(t, newOp(), "completed", c.branch, c.outcome)

			if err != nil {
				t.Fatal(err)
			}
			if got.PRMerged != c.prMerged || got.Started {
				t.Errorf("PRMerged = %v, Started = %v, want %v and false", got.PRMerged, got.Started, c.prMerged)
			}
		})
	}
}

// gateLink is a merge link of item-1: the branch recorded at its start and its outcome, empty while it has none.
type gateLink struct {
	branch  string
	outcome projdomain.MergeOutcome
}

// gateFacts links one merge run per link to item-1 (change export-csv), in order, records each branch and outcome, and
// returns the item and its facts.
func gateFacts(t *testing.T, links []gateLink) (*projdomain.Item, projdomain.Evidence) {
	t.Helper()
	ctx := context.Background()
	store, op := memory.New(), newOp()
	for i, l := range links {
		run := projdomain.RunID("r" + strconv.Itoa(i+1))
		op.add(string(run), "p", "merge-change", "completed")
		if err := store.Links().Link(ctx, run, "item-1", run, projdomain.MergeRun); err != nil {
			t.Fatal(err)
		}
		if err := store.Links().BeginMerge(ctx, run, l.branch, "h1", "b1", "", 0, projdomain.GateEvent{}); err != nil {
			t.Fatal(err)
		}
		if l.outcome != "" {
			if _, err := store.Links().RecordMerge(ctx, run, projapp.MergeRecord{Outcome: l.outcome, Commit: "m1"}, projdomain.GateEvent{}); err != nil {
				t.Fatal(err)
			}
		}
	}
	it, err := projdomain.NewItem(projdomain.ItemSpec{ID: "item-1", Type: projdomain.Task, Title: "Export CSV", Priority: projdomain.P2, Change: "export-csv", Creator: projdomain.Creator{Kind: projdomain.Human, Name: "gregory"}})
	if err != nil {
		t.Fatal(err)
	}
	got, err := wiring.Facts{Links: store.Links(), Op: op}.Facts(ctx, it)
	if err != nil {
		t.Fatal(err)
	}
	return it, got
}

// Spec project-items, requirement "Computed status", scenarios "Verified build branch", "Verified drafting branch" and
// "Merged build branch" (design D7): Verified reads the branch of the newest merge link; PRMerged reads the build branches only.
func TestFactsGate(t *testing.T) {
	const (
		build    = "feat/export-csv"
		change   = "change/export-csv"
		drafting = "docs/propose-export-csv"
	)
	cases := []struct {
		name               string
		links              []gateLink
		verified, prMerged bool
	}{
		{"verified build branch: a verified link of change/export-csv gives Verified", []gateLink{{change, projdomain.MergeVerified}}, true, false},
		{"verified build branch: a verified link of feat/export-csv gives Verified", []gateLink{{build, projdomain.MergeVerified}}, true, false},
		{"verified build branch: a link without outcome after a main_moved link of feat/export-csv gives Verified", []gateLink{{build, projdomain.MergeMainMoved}, {build, ""}}, true, false},
		{"verified build branch: a main_moved link alone gives no Verified", []gateLink{{build, projdomain.MergeMainMoved}}, false, false},
		{"verified build branch: a conflict link after a main_moved link gives no Verified", []gateLink{{build, projdomain.MergeMainMoved}, {build, projdomain.MergeConflict}}, false, false},
		{"merged build branch: a merged link of change/export-csv gives PRMerged", []gateLink{{change, projdomain.MergeMerged}}, false, true},
		{"merged build branch: a merged link of feat/export-csv gives PRMerged", []gateLink{{build, projdomain.MergeMerged}}, false, true},
		{"verified drafting branch: a link without outcome after a main_moved link of docs/propose-export-csv gives Verified", []gateLink{{drafting, projdomain.MergeMainMoved}, {drafting, ""}}, true, false},
		{"verified drafting branch: a merged link of docs/propose-export-csv gives no PRMerged", []gateLink{{drafting, projdomain.MergeMerged}}, false, false},
		{"branch of the newest link: a link without outcome on feat/export-csv after a main_moved link of docs/propose-export-csv gives no Verified", []gateLink{{drafting, projdomain.MergeMainMoved}, {build, ""}}, false, false},
		{"branch of the newest link: a verified link of docs/propose-export-csv then a link without outcome on feat/export-csv gives no Verified", []gateLink{{drafting, projdomain.MergeVerified}, {build, ""}}, false, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			_, got := gateFacts(t, c.links)

			if got.Verified != c.verified || got.PRMerged != c.prMerged {
				t.Errorf("Verified = %v, PRMerged = %v; want %v, %v", got.Verified, got.PRMerged, c.verified, c.prMerged)
			}
		})
	}

	t.Run("verified drafting branch: a verified link of docs/propose-export-csv gives Verified and the backlog item reads in-review", func(t *testing.T) {
		it, got := gateFacts(t, []gateLink{{drafting, projdomain.MergeVerified}})

		if !got.Verified {
			t.Errorf("Verified = false, want true")
		}
		if status := projdomain.ComputeStatus(it, got).Status; status != projdomain.InReview {
			t.Errorf("status = %q, want %q", status, projdomain.InReview)
		}
	})
}
