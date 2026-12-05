package kube

import (
	"cmp"
	"context"
	"log/slog"
	"slices"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/gplanchat/susan/internal/operator/application"
	"github.com/gplanchat/susan/internal/operator/domain"
)

// ProjectRegistry lists the Project resources of the cluster with their repository.
type ProjectRegistry struct {
	r   client.Reader
	log *slog.Logger
}

func NewProjectRegistry(r client.Reader, log *slog.Logger) *ProjectRegistry {
	return &ProjectRegistry{r: r, log: log}
}

// Projects returns the projects sorted by name. A repository that domain.ParseRepository refuses is left empty and
// logged with its project.
func (pr *ProjectRegistry) Projects(ctx context.Context) ([]application.ProjectRepository, error) {
	list := &unstructured.UnstructuredList{}
	list.SetGroupVersionKind(projectGVK.GroupVersion().WithKind("ProjectList"))
	if err := pr.r.List(ctx, list); err != nil {
		return nil, &application.DependencyError{Port: "projects", Op: "list", Err: err}
	}
	projects := make([]application.ProjectRepository, 0, len(list.Items))
	for _, item := range list.Items {
		repository, _, _ := unstructured.NestedString(item.Object, "spec", "repository")
		if _, err := domain.ParseRepository(repository); repository != "" && err != nil {
			pr.log.Warn("a Project resource holds a refused repository", "project", item.GetName())
			repository = ""
		}
		projects = append(projects, application.ProjectRepository{Name: item.GetName(), Repository: repository, FullName: item.GetAnnotations()[RepositoryAnnotation]})
	}
	slices.SortFunc(projects, func(a, b application.ProjectRepository) int { return cmp.Compare(a.Name, b.Name) })
	return projects, nil
}
