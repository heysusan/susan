package kube_test

import (
	"context"
	"errors"
	"reflect"
	"testing"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	"github.com/gplanchat/susan/internal/operator/application"
	"github.com/gplanchat/susan/internal/operator/domain"
	"github.com/gplanchat/susan/internal/operator/infrastructure/kube"
)

var _ application.Rejections = (*kube.RunRepository)(nil)

// noWorkflow is a submission the model refuses: a queued run needs a workflow.
func noWorkflow() kube.WorkflowRun {
	return named(resource("", "change"), "proj-b", "run-no-workflow")
}

func TestPendingListsTheResourcesTheModelRefuses(t *testing.T) {
	repo := newRepo(cluster(t, interceptor.Funcs{}, brokenResource(), noWorkflow(), named(resource("w"), "proj-a", "run-ok")))

	got, err := repo.Pending(context.Background())

	mustDo(t, err)
	want := map[application.Rejection]bool{
		{Project: "proj-a", Run: "run-broken", Field: "startedAt"}:     true,
		{Project: "proj-b", Run: "run-no-workflow", Field: "workflow"}: true,
	}
	if len(got) != 2 || !want[got[0]] || !want[got[1]] {
		t.Errorf("got %v", got)
	}
}

func TestPendingIsEmptyWhenEveryResourceIsValid(t *testing.T) {
	repo := newRepo(cluster(t, interceptor.Funcs{}, resource("w")))

	got, err := repo.Pending(context.Background())

	mustDo(t, err)
	if len(got) != 0 {
		t.Errorf("got %v", got)
	}
}

func TestFailMarksTheResourceFailedWithTheReasonAndTheField(t *testing.T) {
	c := cluster(t, interceptor.Funcs{}, brokenResource())
	repo := newRepo(c)
	rejected := application.Rejection{Project: "proj-a", Run: "run-broken", Field: "startedAt"}

	mustDo(t, repo.Fail(context.Background(), rejected, at(30)))
	run, found, err := repo.Find(context.Background(), "run-broken")
	pending, pendingErr := repo.Pending(context.Background())
	open, openErr := repo.Open(context.Background())

	mustDo(t, err)
	mustDo(t, pendingErr)
	mustDo(t, openErr)
	if !found || run.State() != domain.Failed || !run.FinishedAt().Equal(at(30)) {
		t.Errorf("got found=%v run=%+v", found, run)
	}
	if len(pending) != 0 || len(open) != 0 {
		t.Errorf("the marked resource is still pending %v or open %v", pending, open)
	}
	var obj unstructured.Unstructured
	obj.SetGroupVersionKind(workflowRunKind)
	mustDo(t, c.Get(context.Background(), client.ObjectKey{Namespace: "proj-a", Name: "run-broken"}, &obj))
	status, _, _ := unstructured.NestedStringMap(obj.Object, "status")
	if status["reason"] != "InvalidResource" || status["field"] != "startedAt" {
		t.Errorf("got status %v", status)
	}
	spec, _, _ := unstructured.NestedStringSlice(obj.Object, "spec", "inputNames")
	if !reflect.DeepEqual(spec, []string{"change"}) {
		t.Errorf("the spec changed: %v", spec)
	}
}

func TestFailOfAResourceThatIsGoneSucceeds(t *testing.T) {
	repo := newRepo(cluster(t, interceptor.Funcs{}))

	err := repo.Fail(context.Background(), application.Rejection{Project: "proj-a", Run: "gone", Field: "state"}, at(1))

	mustDo(t, err)
}

func TestAClusterThatCannotAnswerGivesARepositoryErrorOnPendingAndFail(t *testing.T) {
	down := errors.New("connection refused")
	funcs := interceptor.Funcs{
		List: func(context.Context, client.WithWatch, client.ObjectList, ...client.ListOption) error { return down },
		Get: func(context.Context, client.WithWatch, client.ObjectKey, client.Object, ...client.GetOption) error {
			return down
		},
	}
	repo := newRepo(cluster(t, funcs))

	_, pendingErr := repo.Pending(context.Background())
	failErr := repo.Fail(context.Background(), application.Rejection{Project: "proj-a", Run: "r", Field: "state"}, at(1))

	for op, err := range map[string]error{"pending": pendingErr, "fail": failErr} {
		var failed *kube.RepositoryError
		if !errors.As(err, &failed) || failed.Op != op || !errors.Is(err, down) {
			t.Errorf("%s: got %v, want a RepositoryError for %q that wraps the cause", op, err, op)
		}
	}
}
