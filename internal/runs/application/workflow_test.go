package application_test

import (
	"context"
	"errors"
	"testing"

	"github.com/gplanchat/susan/internal/runs/application"
	"github.com/gplanchat/susan/internal/runs/domain"
)

type fakeWorkflows struct {
	calls  [][2]string
	result application.WorkflowDefinition
	err    error
}

func (f *fakeWorkflows) Definition(_ context.Context, project, workflow string) (application.WorkflowDefinition, error) {
	f.calls = append(f.calls, [2]string{project, workflow})
	return f.result, f.err
}

func repoWith(t *testing.T, s domain.Snapshot) *memoryRepo {
	t.Helper()
	repo := newRepo()
	run, err := domain.Open(s)
	if err != nil {
		t.Fatal(err)
	}
	_ = repo.Save(context.Background(), run)
	return repo
}

func TestTheWorkflowOfARunIsAskedToTheServerThatProducedIt(t *testing.T) {
	repo := repoWith(t, domain.Snapshot{ID: "r1", Workflow: "deploy", Project: "park", Status: domain.RunCompleted, StartedAt: t0, FinishedAt: t0})
	source := &fakeWorkflows{result: application.WorkflowDefinition{Name: "deploy", Initial: "build"}}
	got, err := application.NewGetRunWorkflow(repo, source).Execute(context.Background(), "r1")
	if err != nil || got.Definition.Initial != "build" || got.Run.ID() != "r1" {
		t.Fatalf("got %+v, err %v", got, err)
	}
	if len(source.calls) != 1 || source.calls[0] != [2]string{"park", "deploy"} {
		t.Fatalf("calls = %v", source.calls)
	}
}

func TestAnUnknownRunIsNotFoundAndNothingIsAsked(t *testing.T) {
	source := &fakeWorkflows{}
	_, err := application.NewGetRunWorkflow(newRepo(), source).Execute(context.Background(), "nope")
	var missing *application.RunNotFoundError
	if !errors.As(err, &missing) || missing.RunID != "nope" || len(source.calls) != 0 {
		t.Fatalf("err = %v, calls = %v", err, source.calls)
	}
}

func TestARunWithoutAProjectHasNoServerToAsk(t *testing.T) {
	repo := repoWith(t, domain.Snapshot{ID: "r1", Workflow: "deploy", Status: domain.RunCompleted, StartedAt: t0, FinishedAt: t0})
	source := &fakeWorkflows{}
	_, err := application.NewGetRunWorkflow(repo, source).Execute(context.Background(), "r1")
	var none *application.RunHasNoServerError
	if !errors.As(err, &none) || none.RunID != "r1" || len(source.calls) != 0 {
		t.Fatalf("err = %v, calls = %v", err, source.calls)
	}
}

func TestWhatTheSourceRefusesReachesTheCaller(t *testing.T) {
	repo := repoWith(t, domain.Snapshot{ID: "r1", Workflow: "deploy", Project: "park", Status: domain.RunCompleted, StartedAt: t0, FinishedAt: t0})
	for _, want := range []error{
		&application.ServerNotRegisteredError{Project: "park"},
		&application.WorkflowNotFoundError{Project: "park", Workflow: "deploy"},
		&application.WorkflowSourceUnavailableError{Project: "park", Cause: errors.New("down")},
	} {
		_, err := application.NewGetRunWorkflow(repo, &fakeWorkflows{err: want}).Execute(context.Background(), "r1")
		if !errors.Is(err, want) {
			t.Errorf("err = %v, want %v", err, want)
		}
	}
}

func TestAnUnavailableSourceKeepsItsCause(t *testing.T) {
	cause := errors.New("connection refused")
	err := error(&application.WorkflowSourceUnavailableError{Project: "p", Cause: cause})
	if !errors.Is(err, cause) {
		t.Fatal("the cause must be reachable with errors.Is")
	}
}

func TestTheWorkflowOfAnOperatorRunIsNotAskedToAnyServer(t *testing.T) {
	repo := repoWith(t, domain.Snapshot{ID: "o1", Workflow: "deploy", Project: "park", FromOperator: true, Status: domain.RunCompleted, StartedAt: t0, FinishedAt: t0})
	source := &fakeWorkflows{}
	_, err := application.NewGetRunWorkflow(repo, source).Execute(context.Background(), "o1")
	var noServer *application.RunHasNoServerError
	if !errors.As(err, &noServer) || !noServer.FromOperator || len(source.calls) != 0 {
		t.Fatalf("err %v, calls %v", err, source.calls)
	}
}
