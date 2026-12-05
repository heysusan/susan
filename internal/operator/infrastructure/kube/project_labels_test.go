package kube_test

import (
	"context"
	"log/slog"
	"reflect"
	"strings"
	"testing"

	corev1 "k8s.io/api/core/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	"github.com/gplanchat/susan/internal/operator/application"
	"github.com/gplanchat/susan/internal/operator/infrastructure/kube"
)

// The Project resource an attributed id names carries the owner in a label and the full name in an annotation: the id
// says nothing of the repository, the labels do.
func TestARecordedProjectCarriesItsOwnerAndItsRepository(t *testing.T) {
	c := fake.NewClientBuilder().Build()
	pc := kube.NewProjectCluster(c, provisionConfig())
	_, err := pc.RecordRepository(context.Background(), "prj-7k3q9x2m", "GPlanchat/Park")
	mustDo(t, err)
	obj := readProject(t, c, "prj-7k3q9x2m")
	if got := obj.GetLabels()[kube.OwnerLabel]; got != "gplanchat" {
		t.Errorf("label %s = %q, want gplanchat", kube.OwnerLabel, got)
	}
	if got := obj.GetAnnotations()[kube.RepositoryAnnotation]; got != "GPlanchat/Park" {
		t.Errorf("annotation %s = %q, want GPlanchat/Park", kube.RepositoryAnnotation, got)
	}
}

// An owner is cut to the rules of a label value: 63 characters at most, a letter or a digit first and last.
func TestTheOwnerLabelFollowsTheRulesOfALabelValue(t *testing.T) {
	long := strings.Repeat("a", 70) + "-"
	for owner, want := range map[string]string{"gplanchat": "gplanchat", "Org.Name_": "org.name", long: strings.Repeat("a", 63), "_x-": "x", "...": ""} {
		if got := kube.OwnerLabelValue(owner); got != want {
			t.Errorf("OwnerLabelValue(%q) = %q, want %q", owner, got, want)
		}
	}
}

// The registry answers the project of a repository without regard to case, as Forgejo compares names.
func TestFindByRepositoryIgnoresTheCase(t *testing.T) {
	c := fake.NewClientBuilder().WithObjects(
		projectResource(t, "park", "gplanchat/park"),
		projectResource(t, "ext", "github.com:gplanchat/app"),
	).Build()
	pc := kube.NewProjectCluster(c, provisionConfig())
	for repository, want := range map[string]string{"GPlanchat/PARK": "park", "gplanchat/app": "", "github.com:gplanchat/app": "ext", "x/y": ""} {
		project, found, err := pc.FindByRepository(context.Background(), repository)
		mustDo(t, err)
		if string(project) != want || found != (want != "") {
			t.Errorf("FindByRepository(%q) = %q, %v; want %q", repository, project, found, want)
		}
	}
}

// The namespace of a project carries the same owner label and repository annotation as its Project resource.
func TestTheNamespaceOfAProjectCarriesItsOwnerAndItsRepository(t *testing.T) {
	c := fake.NewClientBuilder().Build()
	pc := kube.NewProjectCluster(c, provisionConfig())
	_, err := pc.RecordRepository(context.Background(), "prj-7k3q9x2m", "GPlanchat/Park")
	mustDo(t, err)
	mustDo(t, pc.Ensure(context.Background(), "prj-7k3q9x2m", "namespace"))
	var ns corev1.Namespace
	mustDo(t, c.Get(context.Background(), client.ObjectKey{Name: "prj-7k3q9x2m"}, &ns))
	if ns.Labels[kube.ProjectLabel] != "true" || ns.Labels[kube.OwnerLabel] != "gplanchat" || ns.Annotations[kube.RepositoryAnnotation] != "GPlanchat/Park" {
		t.Errorf("labels %v, annotations %v", ns.Labels, ns.Annotations)
	}
}

// A namespace without Project resource (a project prepared before the registry) is marked, without the other labels.
func TestTheNamespaceOfAProjectWithoutResourceIsOnlyMarked(t *testing.T) {
	c := fake.NewClientBuilder().Build()
	pc := kube.NewProjectCluster(c, provisionConfig())
	mustDo(t, pc.Ensure(context.Background(), "park", "namespace"))
	var ns corev1.Namespace
	mustDo(t, c.Get(context.Background(), client.ObjectKey{Name: "park"}, &ns))
	if ns.Labels[kube.ProjectLabel] != "true" || ns.Labels[kube.OwnerLabel] != "" || ns.Annotations[kube.RepositoryAnnotation] != "" {
		t.Errorf("labels %v, annotations %v", ns.Labels, ns.Annotations)
	}
}

// The registry gives the full name of the annotation; a project recorded before it has none.
func TestTheRegistryGivesTheFullNameOfEachProject(t *testing.T) {
	attributed := projectResource(t, "prj-7k3q9x2m", "GPlanchat/Park")
	attributed.SetAnnotations(map[string]string{kube.RepositoryAnnotation: "GPlanchat/Park"})
	c := fake.NewClientBuilder().WithObjects(attributed, projectResource(t, "park", "gplanchat/park-app")).Build()
	got, err := kube.NewProjectRegistry(c, slog.New(slog.DiscardHandler)).Projects(context.Background())
	mustDo(t, err)
	want := []application.ProjectRepository{
		{Name: "park", Repository: "gplanchat/park-app"},
		{Name: "prj-7k3q9x2m", Repository: "GPlanchat/Park", FullName: "GPlanchat/Park"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("Projects = %v, want %v", got, want)
	}
}
