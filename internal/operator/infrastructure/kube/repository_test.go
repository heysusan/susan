package kube_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"reflect"
	"strings"
	"testing"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	"github.com/gplanchat/susan/internal/operator/application"
	"github.com/gplanchat/susan/internal/operator/domain"
	"github.com/gplanchat/susan/internal/operator/infrastructure/kube"
)

var _ application.RunRepository = (*kube.RunRepository)(nil)

func newRepo(c client.Client) *kube.RunRepository {
	return kube.NewRunRepository(c, slog.New(slog.DiscardHandler))
}

var workflowRunKind = schema.GroupVersionKind{Group: "nexus.dashboard", Version: "v1alpha1", Kind: "WorkflowRun"}

// stored turns a resource into the object the cluster client holds, status included.
func stored(t *testing.T, res kube.WorkflowRun) *unstructured.Unstructured {
	t.Helper()
	data, err := json.Marshal(res)
	mustDo(t, err)
	obj := &unstructured.Unstructured{}
	mustDo(t, obj.UnmarshalJSON(data))
	return obj
}

// cluster is a fake API server that holds the given resources and serves WorkflowRun with a status subresource.
func cluster(t *testing.T, funcs interceptor.Funcs, held ...kube.WorkflowRun) client.Client {
	t.Helper()
	status := &unstructured.Unstructured{}
	status.SetGroupVersionKind(workflowRunKind)
	builder := fake.NewClientBuilder().WithStatusSubresource(status).WithInterceptorFuncs(funcs)
	for _, res := range held {
		builder = builder.WithObjects(stored(t, res))
	}
	return builder.Build()
}

func named(res kube.WorkflowRun, project, id string) kube.WorkflowRun {
	res.Metadata.Namespace, res.Metadata.Name = project, id
	return res
}

func TestFindReadsARunSubmittedByAClientAsQueued(t *testing.T) {
	repo := newRepo(cluster(t, interceptor.Funcs{}, resource("w", "change")))

	run, found, err := repo.Find(context.Background(), "run-1")

	mustDo(t, err)
	if !found || run.State() != domain.Queued || run.Project() != "proj-a" || run.Workflow() != "w" {
		t.Errorf("got found=%v run=%+v", found, run)
	}
}

func TestFindTellsWhenNoResourceHasThatName(t *testing.T) {
	repo := newRepo(cluster(t, interceptor.Funcs{}, resource("w")))

	run, found, err := repo.Find(context.Background(), "run-2")

	mustDo(t, err)
	if found || run != nil {
		t.Errorf("got found=%v run=%v", found, run)
	}
}

func TestFindLooksInEveryProject(t *testing.T) {
	repo := newRepo(cluster(t, interceptor.Funcs{},
		named(resource("w"), "proj-a", "run-1"), named(resource("w"), "proj-b", "run-2")))

	run, found, err := repo.Find(context.Background(), "run-2")

	mustDo(t, err)
	if !found || run.Project() != "proj-b" {
		t.Errorf("got found=%v run=%+v", found, run)
	}
}

func TestARunSavedThenFoundIsTheRunThatWasSaved(t *testing.T) {
	for name, run := range runsInEveryState(t) {
		t.Run(name, func(t *testing.T) {
			repo := newRepo(cluster(t, interceptor.Funcs{}))

			mustDo(t, repo.Save(context.Background(), run))
			got, found, err := repo.Find(context.Background(), run.ID())

			mustDo(t, err)
			if !found || !reflect.DeepEqual(got.Snapshot(), run.Snapshot()) {
				t.Errorf("got found=%v %+v, want %+v", found, got, run.Snapshot())
			}
		})
	}
}

func TestSavingAgainWritesTheNewStatusOfTheStoredRun(t *testing.T) {
	repo := newRepo(cluster(t, interceptor.Funcs{}, resource("w", "change")))
	run, _, err := repo.Find(context.Background(), "run-1")
	mustDo(t, err)
	mustDo(t, run.Admit(at(1)))
	mustDo(t, run.Hello(at(2)))

	mustDo(t, repo.Save(context.Background(), run))
	got, _, err := repo.Find(context.Background(), "run-1")

	mustDo(t, err)
	if got.State() != domain.Running || !got.StartedAt().Equal(at(2)) {
		t.Errorf("got state %s started at %v", got.State(), got.StartedAt())
	}
}

func TestOpenReturnsTheRunsThatAreNotTerminal(t *testing.T) {
	repo := newRepo(cluster(t, interceptor.Funcs{}))
	for name, run := range runsInEveryState(t) {
		mustDo(t, repo.Save(context.Background(), named2(t, run, name)))
	}

	open, err := repo.Open(context.Background())

	mustDo(t, err)
	for _, run := range open {
		if run.State().IsTerminal() {
			t.Errorf("got a %s run", run.State())
		}
	}
	if len(open) != 3 {
		t.Errorf("got %d open runs, want 3 (queued, starting, running)", len(open))
	}
}

// named2 gives a run its own identity, so that one cluster can hold a run in every state.
func named2(t *testing.T, run *domain.Run, name string) *domain.Run {
	t.Helper()
	snap := run.Snapshot()
	snap.ID = domain.RunID(name)
	out, err := domain.Restore(snap)
	mustDo(t, err)
	return out
}

// brokenResource is stored as running although it never started, which the model refuses.
func brokenResource() kube.WorkflowRun {
	broken := named(resource("w", "change"), "proj-a", "run-broken")
	broken.Status = kube.Status{State: "running"}
	return broken
}

func TestAResourceWhoseStatusContradictsTheModelDoesNotBlockTheOthers(t *testing.T) {
	var logs bytes.Buffer
	repo := kube.NewRunRepository(
		cluster(t, interceptor.Funcs{}, brokenResource(), named(resource("w"), "proj-b", "run-ok")),
		slog.New(slog.NewTextHandler(&logs, nil)))

	open, openErr := repo.Open(context.Background())
	ok, foundOK, okErr := repo.Find(context.Background(), "run-ok")
	_, foundBroken, brokenErr := repo.Find(context.Background(), "run-broken")

	mustDo(t, openErr)
	mustDo(t, okErr)
	mustDo(t, brokenErr)
	if len(open) != 1 || open[0].ID() != "run-ok" || !foundOK || ok.ID() != "run-ok" {
		t.Errorf("got %d open runs, found run-ok: %v", len(open), foundOK)
	}
	if foundBroken {
		t.Error("the broken resource is returned as a run")
	}
}

func TestASkippedResourceIsLoggedWithItsProjectAndNameOnly(t *testing.T) {
	var logs bytes.Buffer
	repo := kube.NewRunRepository(cluster(t, interceptor.Funcs{}, brokenResource()), slog.New(slog.NewTextHandler(&logs, nil)))

	_, err := repo.Open(context.Background())

	mustDo(t, err)
	line := logs.String()
	for _, want := range []string{"level=WARN", "project=proj-a", "run=run-broken", "field=startedAt"} {
		if !strings.Contains(line, want) {
			t.Errorf("the log lacks %q: %s", want, line)
		}
	}
	if strings.Contains(line, "change") {
		t.Errorf("the log mentions an input name: %s", line)
	}
}

func TestAClusterThatCannotAnswerGivesARepositoryErrorWithItsCause(t *testing.T) {
	down := errors.New("connection refused")
	funcs := interceptor.Funcs{
		List: func(context.Context, client.WithWatch, client.ObjectList, ...client.ListOption) error { return down },
	}
	repo := newRepo(cluster(t, funcs))

	_, _, findErr := repo.Find(context.Background(), "run-1")
	_, openErr := repo.Open(context.Background())

	for op, err := range map[string]error{"find": findErr, "open": openErr} {
		var failed *kube.RepositoryError
		if !errors.As(err, &failed) || failed.Op != op || !errors.Is(err, down) {
			t.Errorf("%s: got %v, want a RepositoryError for %q that wraps the cause", op, err, op)
		}
	}
}

func TestAllReturnsEveryRunTerminalOnesIncluded(t *testing.T) {
	repo := newRepo(cluster(t, interceptor.Funcs{}))
	for name, run := range runsInEveryState(t) {
		mustDo(t, repo.Save(context.Background(), named2(t, run, name)))
	}

	all, err := repo.All(context.Background())

	mustDo(t, err)
	if len(all) != len(runsInEveryState(t)) {
		t.Errorf("got %d runs, want %d", len(all), len(runsInEveryState(t)))
	}
}
