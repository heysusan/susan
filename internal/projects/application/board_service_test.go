package application_test

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/gplanchat/susan/internal/projects/application"
	"github.com/gplanchat/susan/internal/projects/domain"
)

// runFacts is a RunStatuses whose runs a test sets; a run it does not hold is not listed.
type runFacts map[domain.RunID]application.RunFact

func (r runFacts) Run(_ context.Context, id domain.RunID) (application.RunFact, bool, error) {
	f, ok := r[id]
	return f, ok, nil
}

// boardRig holds tasks of acme and gregory, a catalog whose acme/site has two milestones, and runs.
type boardRig struct {
	*env
	runs runFacts
}

func newBoardRig(t *testing.T) *boardRig {
	t.Helper()
	e := newEnv(t)
	ctx := context.Background()
	e.svc.Links = e.store.Links()
	m := &milestoneStub{milestones: map[string][]application.ForgeMilestone{
		"acme/site": {{ID: 1, Title: "Tôt", DueOn: now.Add(24 * time.Hour)}, {ID: 2, Title: "Tard", DueOn: now.Add(48 * time.Hour)}},
	}}
	e.svc.Catalog = milestoneCatalog(t, m, &clock{now})
	r := &boardRig{env: e, runs: runFacts{}}
	e.svc.RunFacts = r.runs
	_ = e.store.Items().Save(ctx, mustItem(t, "a", "", domain.P2, 0)) // the item of newEnv: an idea without client
	return r
}

// add stores a task of a project, with its title, priority and milestone; ready makes it confirmed.
func (r *boardRig) add(t *testing.T, id, project, title string, p domain.Priority, m domain.MilestoneID, ready bool) {
	t.Helper()
	i, err := domain.NewItem(domain.ItemSpec{
		ID: domain.ItemID(id), Type: domain.Task, Title: title, Priority: p, Project: project, Milestone: m,
		Creator: domain.Creator{Kind: domain.Human, Name: "gregory"},
	})
	if err != nil {
		t.Fatal(err)
	}
	_ = r.store.Items().Save(context.Background(), i)
	if ready {
		r.facts[domain.ItemID(id)] = domain.Evidence{Confirmed: true}
	}
}

func (r *boardRig) run(t *testing.T, item, run, status string, finished time.Time) {
	t.Helper()
	if err := r.store.Links().Link(context.Background(), domain.RunID(run), domain.ItemID(item), domain.RunID(run), ""); err != nil {
		t.Fatal(err)
	}
	r.runs[domain.RunID(run)] = application.RunFact{Status: status, StartedAt: finished.Add(-time.Hour), FinishedAt: finished}
}

func cardIDs(c application.BoardColumn) []string {
	out := make([]string, len(c.Cards))
	for k, card := range c.Cards {
		out[k] = string(card.View.Item.ID())
	}
	return out
}

func column(b application.Board, id application.Column) application.BoardColumn {
	for _, c := range b.Columns {
		if c.ID == id {
			return c
		}
	}
	return application.BoardColumn{}
}

func TestTheBoardOrdersACardByPriorityThenMilestoneThenFrenchTitle(t *testing.T) {
	r := newBoardRig(t)
	r.add(t, "r1", "acme/site", "Zèbre", domain.P1, 0, true)
	r.add(t, "r2", "acme/site", "étude", domain.P1, 0, true)
	r.add(t, "r3", "acme/site", "École", domain.P1, 0, true)
	r.add(t, "r4", "acme/site", "Tard", domain.P1, 2, true)
	r.add(t, "r5", "acme/site", "Tôt", domain.P1, 1, true)
	r.add(t, "r6", "acme/site", "Urgent", domain.P0, 0, true)
	r.add(t, "r7", "acme/site", "Lancée", domain.P0, 0, true)
	r.run(t, "r7", "run-7", "running", time.Time{})
	r.add(t, "x", "acme/site", "Epic", domain.P0, 0, true)
	epic, _ := domain.NewItem(domain.ItemSpec{ID: "x", Type: domain.Epic, Title: "Epic", Priority: domain.P0, Creator: you})
	_ = r.store.Items().Save(context.Background(), epic)

	b, err := r.svc.Board(context.Background(), application.BoardQuery{PerColumn: 4})
	if err != nil {
		t.Fatal(err)
	}
	if got := len(b.Columns); got != 7 {
		t.Fatalf("%d columns, want 7", got)
	}
	ready := column(b, application.ColumnReady)
	if want := []string{"r6", "r5", "r4", "r3"}; !slices.Equal(cardIDs(ready), want) || ready.Total != 6 {
		t.Errorf("ready %v (total %d), want %v (total 6)", cardIDs(ready), ready.Total, want)
	}
	inProgress := column(b, application.ColumnInProgress)
	if !slices.Equal(cardIDs(inProgress), []string{"r7"}) || inProgress.Cards[0].LastRun == nil || inProgress.Cards[0].LastRun.Status != "running" {
		t.Errorf("in progress %v", cardIDs(inProgress))
	}
	if idea := column(b, application.ColumnIdea); !slices.Equal(cardIDs(idea), []string{"a"}) {
		t.Errorf("idea %v, want [a]", cardIDs(idea))
	}

	all, _ := r.svc.Board(context.Background(), application.BoardQuery{PerColumn: 20})
	if want := []string{"r6", "r5", "r4", "r3", "r2", "r1"}; !slices.Equal(cardIDs(column(all, application.ColumnReady)), want) {
		t.Errorf("ready %v, want %v", cardIDs(column(all, application.ColumnReady)), want)
	}
}

func TestTheBoardFiltersByClientsAndCountsTheCardsOfEveryClient(t *testing.T) {
	r := newBoardRig(t)
	r.add(t, "s1", "acme/site", "Site", domain.P1, 0, true)
	r.add(t, "s2", "acme/api", "Api", domain.P3, 0, false)
	r.add(t, "n1", "gregory/notes", "Notes", domain.P1, 0, true)
	r.add(t, "o1", "other/x", "Other", domain.P2, 0, true)

	b, err := r.svc.Board(context.Background(), application.BoardQuery{
		Filter: application.ItemFilter{Clients: []string{"acme", "GREGORY"}, Priorities: []domain.Priority{domain.P1, domain.P3}}, PerColumn: 20,
	})
	if err != nil {
		t.Fatal(err)
	}
	if got := cardIDs(column(b, application.ColumnReady)); !slices.Equal(got, []string{"n1", "s1"}) {
		t.Errorf("ready %v, want [n1 s1]", got)
	}
	if got := cardIDs(column(b, application.ColumnIdea)); !slices.Equal(got, []string{"s2"}) {
		t.Errorf("idea %v, want [s2]", got)
	}
	want := []application.ClientCount{{Client: "acme", Cards: 2}, {Client: "gregory", Cards: 1}}
	if !slices.Equal(b.Clients, want) {
		t.Errorf("clients %+v, want %+v (other/x is P2, out of the priority filter)", b.Clients, want)
	}
}

func TestAFailedCardSaysTheStepThatFailedAndAShortCauseWithoutTheTrace(t *testing.T) {
	r := newBoardRig(t)
	r.add(t, "f1", "acme/site", "Apply", domain.P1, 0, true)
	r.add(t, "f2", "acme/site", "Clone", domain.P1, 0, true)
	r.add(t, "f3", "acme/site", "Long", domain.P1, 0, true)
	r.add(t, "ok", "acme/site", "Done", domain.P1, 0, true)
	r.run(t, "f1", "run-1", "failed", now)
	r.runs["run-1"] = application.RunFact{
		Status: "failed", FailedStep: "apply",
		FailedOutput: "Traceback (most recent call last):\n  File \"run.py\", line 3, in <module>\n    main()\nValueError: \x1b[31mthe change has no tasks\x1b[0m\n\n",
	}
	r.run(t, "f2", "run-2", "lost", now)
	r.runs["run-2"] = application.RunFact{Status: "lost", FailureReason: "WorkspaceCloneFailed", FailureMessage: "git clone of acme/site failed\nfatal: repository not found"}
	r.run(t, "f3", "run-3", "failed", now)
	r.runs["run-3"] = application.RunFact{Status: "failed", FailedStep: "test", FailedOutput: "Error: " + strings.Repeat("é", 300) + "\n    at check (test.js:1:1)\n    at main (test.js:9:1)\n"}
	r.run(t, "ok", "run-4", "completed", now)
	r.runs["run-4"] = application.RunFact{Status: "completed", FailedStep: "lint", FailedOutput: "a step failed but the run went on"}

	b, err := r.svc.Board(context.Background(), application.BoardQuery{})
	if err != nil {
		t.Fatal(err)
	}
	causes := map[string]*application.RunCause{}
	for _, c := range b.Columns {
		for _, card := range c.Cards {
			if card.LastRun != nil {
				causes[string(card.View.Item.ID())] = card.LastRun.Cause
			}
		}
	}
	if got, want := causes["f1"], (application.RunCause{Step: "apply", Summary: "ValueError: the change has no tasks"}); got == nil || *got != want {
		t.Errorf("cause of f1 %+v, want %+v", got, want)
	}
	if got, want := causes["f2"], (application.RunCause{Reason: "WorkspaceCloneFailed", Summary: "git clone of acme/site failed"}); got == nil || *got != want {
		t.Errorf("cause of f2 %+v, want %+v", got, want)
	}
	if got := causes["f3"]; got == nil || got.Step != "test" || utf8.RuneCountInString(got.Summary) != application.MaxCauseRunes ||
		!strings.HasPrefix(got.Summary, "Error: éé") || !strings.HasSuffix(got.Summary, "…") {
		t.Errorf("cause of f3 %+v, want the error line cut at %d runes with « … »", got, application.MaxCauseRunes)
	}
	if got := causes["ok"]; got != nil {
		t.Errorf("cause of a completed run %+v, want none", got)
	}
}

func TestAnActiveCardCarriesTheProgressOfItsRunAndAFinishedOneDoesNot(t *testing.T) {
	r := newBoardRig(t)
	r.add(t, "p1", "acme/site", "Running", domain.P1, 0, true)
	r.add(t, "p2", "acme/site", "Done", domain.P1, 0, true)
	start := now.Add(-5 * time.Minute)
	r.run(t, "p1", "run-1", "running", now)
	r.runs["run-1"] = application.RunFact{
		Status: "running", StartedAt: start, Workflow: "openspec-tdd/flow-apply", CurrentStep: "test", StepsDone: 2, StepsTotal: 6,
	}
	r.run(t, "p2", "run-2", "completed", now)
	r.runs["run-2"] = application.RunFact{Status: "completed", StartedAt: start, Workflow: "openspec-tdd/flow-apply", StepsDone: 6, StepsTotal: 6}

	b, err := r.svc.Board(context.Background(), application.BoardQuery{})
	if err != nil {
		t.Fatal(err)
	}
	progress := map[string]*application.RunProgress{}
	for _, c := range b.Columns {
		for _, card := range c.Cards {
			if card.LastRun != nil {
				progress[string(card.View.Item.ID())] = card.LastRun.Progress
			}
		}
	}
	want := application.RunProgress{Workflow: "openspec-tdd/flow-apply", CurrentStep: "test", StepsDone: 2, StepsTotal: 6, StartedAt: start}
	if got := progress["p1"]; got == nil || *got != want {
		t.Errorf("progress of p1 %+v, want %+v", got, want)
	}
	if got := progress["p2"]; got != nil {
		t.Errorf("progress of a finished run %+v, want none", got)
	}
}
