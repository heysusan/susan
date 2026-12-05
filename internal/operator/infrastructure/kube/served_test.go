package kube_test

import (
	"context"
	"errors"
	"testing"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	"github.com/gplanchat/susan/internal/operator/application"
	"github.com/gplanchat/susan/internal/operator/domain"
	"github.com/gplanchat/susan/internal/operator/infrastructure/kube"
)

func namespace(name string, labels map[string]string) *corev1.Namespace {
	return &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: name, Labels: labels}}
}

func TestAProjectIsAKnownNamespaceWithTheProjectLabel(t *testing.T) {
	c := fake.NewClientBuilder().WithObjects(
		namespace("proj-a", map[string]string{kube.ProjectLabel: "true"}),
		namespace("kube-system", nil),
		namespace("proj-off", map[string]string{kube.ProjectLabel: "false"}),
	).Build()
	projects := kube.NewNamespaces(c)

	for project, want := range map[domain.ProjectID]bool{"proj-a": true, "kube-system": false, "proj-off": false, "missing": false} {
		got, err := projects.Known(context.Background(), project)
		if err != nil || got != want {
			t.Errorf("%s: got %v, %v, want %v", project, got, err, want)
		}
	}
}

func TestANamespaceLookupThatFailsIsAnErrorAndNotAnUnknownProject(t *testing.T) {
	down := errors.New("connection refused")
	c := fake.NewClientBuilder().WithInterceptorFuncs(interceptor.Funcs{
		Get: func(context.Context, client.WithWatch, client.ObjectKey, client.Object, ...client.GetOption) error {
			return down
		},
	}).Build()

	known, err := kube.NewNamespaces(c).Known(context.Background(), "proj-a")

	var failed *kube.RepositoryError
	if known || !errors.As(err, &failed) || failed.Op != "known" || !errors.Is(err, down) {
		t.Errorf("got %v, %v", known, err)
	}
}

type onlyProjects map[domain.ProjectID]bool

func (p onlyProjects) Known(_ context.Context, id domain.ProjectID) (bool, error) { return p[id], nil }

type failingProjects struct{ err error }

func (p failingProjects) Known(context.Context, domain.ProjectID) (bool, error) { return false, p.err }

func servedRepo(t *testing.T, projects application.Projects) *kube.ServedRuns {
	t.Helper()
	inner := newRepo(cluster(t, interceptor.Funcs{},
		named(resource("w"), "proj-a", "run-a"), named(resource("w"), "proj-other", "run-other"),
		named(brokenResource(), "proj-other", "run-broken-other"), brokenResource()))
	return kube.NewServedRuns(inner, projects)
}

func TestServedRunsHidesTheRunsOfProjectsTheOperatorDoesNotServe(t *testing.T) {
	repo := servedRepo(t, onlyProjects{"proj-a": true})

	open, openErr := repo.Open(context.Background())
	_, foundOther, findErr := repo.Find(context.Background(), "run-other")
	_, foundA, _ := repo.Find(context.Background(), "run-a")

	mustDo(t, openErr)
	mustDo(t, findErr)
	if len(open) != 1 || open[0].ID() != "run-a" || foundOther || !foundA {
		t.Errorf("got %d open runs, found run-other %v, found run-a %v", len(open), foundOther, foundA)
	}
}

func TestServedRunsNeverMarksTheResourcesOfOtherProjects(t *testing.T) {
	repo := servedRepo(t, onlyProjects{"proj-a": true})

	pending, err := repo.Pending(context.Background())

	mustDo(t, err)
	if len(pending) != 1 || pending[0].Run != "run-broken" {
		t.Errorf("got %v, want only the resource of the served project", pending)
	}
}

func TestServedRunsSavesAndFailsThroughToTheRepository(t *testing.T) {
	repo := servedRepo(t, onlyProjects{"proj-a": true})
	run, err := domain.Request("run-new", "proj-a", "w", nil, t0)
	mustDo(t, err)

	mustDo(t, repo.Save(context.Background(), run))
	got, found, err := repo.Find(context.Background(), "run-new")

	mustDo(t, err)
	if !found || got.ID() != "run-new" {
		t.Errorf("got found=%v %v", found, got)
	}
}

func TestServedRunsFailsWhenTheProjectsCannotBeRead(t *testing.T) {
	down := errors.New("connection refused")
	repo := servedRepo(t, failingProjects{down})

	_, openErr := repo.Open(context.Background())
	_, _, findErr := repo.Find(context.Background(), "run-a")
	_, pendingErr := repo.Pending(context.Background())

	for op, err := range map[string]error{"open": openErr, "find": findErr, "pending": pendingErr} {
		var failed *kube.RepositoryError
		if !errors.As(err, &failed) || failed.Op != op || !errors.Is(err, down) {
			t.Errorf("%s: got %v, want a RepositoryError for %q that wraps the cause", op, err, op)
		}
	}
}

var (
	_ application.RunRepository = (*kube.ServedRuns)(nil)
	_ application.Rejections    = (*kube.ServedRuns)(nil)
	_ application.Projects      = (*kube.Namespaces)(nil)
)

func TestServedRunsListsOnlyTheRunsOfServedProjects(t *testing.T) {
	repo := servedRepo(t, onlyProjects{"proj-a": true})

	all, err := repo.All(context.Background())

	mustDo(t, err)
	if len(all) != 1 || all[0].ID() != "run-a" {
		t.Errorf("got %d runs", len(all))
	}
}
