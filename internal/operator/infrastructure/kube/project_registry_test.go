package kube_test

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"reflect"
	"strings"
	"testing"

	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	"github.com/gplanchat/susan/internal/operator/application"
	"github.com/gplanchat/susan/internal/operator/infrastructure/kube"
)

var _ application.ProjectSource = (*kube.ProjectRegistry)(nil)

// Scenario « List on the cluster », seen from the source: the Project resources sorted by name, with their repository.
func TestProjectRegistryListsSortedByName(t *testing.T) {
	c := fake.NewClientBuilder().WithObjects(
		projectResource(t, "park", "gplanchat/park-app"),
		projectResource(t, "app", "github.com:org/app"),
	).Build()
	got, err := kube.NewProjectRegistry(c, slog.New(slog.DiscardHandler)).Projects(context.Background())
	mustDo(t, err)
	want := []application.ProjectRepository{{Name: "app", Repository: "github.com:org/app"}, {Name: "park", Repository: "gplanchat/park-app"}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("Projects = %v, want %v", got, want)
	}
}

// Without Project resource, the list is empty, not nil, and the read is no error.
func TestProjectRegistryEmpty(t *testing.T) {
	got, err := kube.NewProjectRegistry(fake.NewClientBuilder().Build(), slog.New(slog.DiscardHandler)).Projects(context.Background())
	mustDo(t, err)
	if got == nil || len(got) != 0 {
		t.Errorf("Projects = %#v, want an empty slice", got)
	}
}

// A resource whose repository domain.ParseRepository refuses (a CRD applied without its pattern) is listed without
// repository, and the registry logs it with the project.
func TestProjectRegistryRefusedRepositoryIsListedWithout(t *testing.T) {
	var logs bytes.Buffer
	c := fake.NewClientBuilder().WithObjects(projectResource(t, "odd", "../x")).Build()
	got, err := kube.NewProjectRegistry(c, slog.New(slog.NewTextHandler(&logs, nil))).Projects(context.Background())
	mustDo(t, err)
	want := []application.ProjectRepository{{Name: "odd"}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("Projects = %v, want %v", got, want)
	}
	for _, s := range []string{"a Project resource holds a refused repository", "project=odd"} {
		if !strings.Contains(logs.String(), s) {
			t.Errorf("log = %q, want it to hold %q", logs.String(), s)
		}
	}
}

// Scenario « Source unreadable », seen from the source: an API error is a *application.DependencyError on the port
// projects, operation list, whose cause is that error.
func TestProjectRegistryAPIErrorIsADependencyError(t *testing.T) {
	boom := errors.New("api down")
	c := fake.NewClientBuilder().WithInterceptorFuncs(interceptor.Funcs{
		List: func(context.Context, client.WithWatch, client.ObjectList, ...client.ListOption) error { return boom },
	}).Build()
	_, err := kube.NewProjectRegistry(c, slog.New(slog.DiscardHandler)).Projects(context.Background())
	var depErr *application.DependencyError
	if !errors.As(err, &depErr) {
		t.Fatalf("err = %v, want a *application.DependencyError", err)
	}
	if depErr.Port != "projects" || depErr.Op != "list" {
		t.Errorf("Port, Op = %q, %q; want projects, list", depErr.Port, depErr.Op)
	}
	if !errors.Is(err, boom) {
		t.Errorf("err = %v, want the API error as cause", err)
	}
}
