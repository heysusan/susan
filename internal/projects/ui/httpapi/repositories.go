package httpapi

import (
	"context"

	"github.com/gplanchat/susan/internal/projects/application"
)

func (s *Server) ListRepositories(_ context.Context, req ListRepositoriesRequestObject) (ListRepositoriesResponseObject, error) {
	f := application.RepositoryFilter{Query: deref(req.Params.Q), Owner: deref(req.Params.Owner), Limit: derefInt(req.Params.Limit), Page: derefInt(req.Params.Page)}
	var list application.RepositoryList
	if s.Repositories != nil {
		list = s.Repositories.List(f)
	} else {
		list = (&application.RepositoryCatalog{}).List(f)
	}
	out := RepositoryList{
		Repositories: make([]ForgeRepository, 0, len(list.Repositories)),
		Total:        list.Total, Page: list.Page, Limit: list.Limit, State: RepositoryListState(list.State),
	}
	if !list.RefreshedAt.IsZero() {
		at := list.RefreshedAt
		out.RefreshedAt = &at
	}
	for _, r := range list.Repositories {
		out.Repositories = append(out.Repositories, ForgeRepository{
			FullName: r.FullName, Owner: r.Owner, Name: r.Name, Private: r.Private, Archived: r.Archived,
			Mirror: r.Mirror, Empty: r.Empty, DefaultBranch: r.DefaultBranch, Project: optional(r.Project),
		})
	}
	return ListRepositories200JSONResponse(out), nil
}
