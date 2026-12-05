package httpapi

import (
	"context"
	"net/http"
	"strconv"
	"strings"

	"github.com/gplanchat/susan/internal/projects/application"
	"github.com/gplanchat/susan/internal/projects/domain"
)

// invalidFilterError means a query parameter of a list holds a value the contract does not allow. Param names it.
type invalidFilterError struct{ Param string }

func (*invalidFilterError) Error() string {
	return "A filter of the query holds a value the contract does not allow."
}

// repositoryNotFoundError means the forge lists no such repository.
type repositoryNotFoundError struct{ Repository string }

func (*repositoryNotFoundError) Error() string { return "The forge lists no such repository." }

// itemFilterOf reads the filters that GET /items and GET /board share.
func itemFilterOf(clients, repositories *[]string, priorities *[]Priority, milestone *string) (application.ItemFilter, error) {
	f := application.ItemFilter{}
	if clients != nil {
		f.Clients = *clients
	}
	if repositories != nil {
		f.Repositories = *repositories
	}
	if priorities != nil {
		for _, p := range *priorities {
			parsed, ok := domain.ParsePriority(string(p))
			if !ok {
				return f, &invalidFilterError{Param: "priority"}
			}
			f.Priorities = append(f.Priorities, parsed)
		}
	}
	if milestone != nil {
		if *milestone == "none" {
			f.Milestone = application.WithoutMilestone()
		} else {
			id, err := strconv.ParseInt(*milestone, 10, 64)
			if err != nil || id < 1 {
				return f, &invalidFilterError{Param: "milestone"}
			}
			f.Milestone = application.MilestoneIs(domain.MilestoneID(id))
		}
	}
	return f, nil
}

func (s *Server) GetBoard(ctx context.Context, req GetBoardRequestObject) (GetBoardResponseObject, error) {
	p := req.Params
	f, err := itemFilterOf(p.Client, p.Repository, p.Priority, p.Milestone)
	if err != nil {
		return nil, err
	}
	perColumn := derefInt(p.PerColumn)
	if p.PerColumn != nil && (perColumn < 1 || perColumn > 200) {
		return nil, &invalidFilterError{Param: "perColumn"}
	}
	b, err := s.svc.Board(ctx, application.BoardQuery{Filter: f, PerColumn: perColumn})
	if err != nil {
		return nil, err
	}
	out := Board{Columns: make([]BoardColumn, 0, len(b.Columns)), Clients: make([]ClientCount, 0, len(b.Clients))}
	for _, c := range b.Columns {
		col := BoardColumn{Id: BoardColumnId(c.ID), Total: c.Total, Cards: make([]BoardCard, 0, len(c.Cards))}
		for _, card := range c.Cards {
			bc := BoardCard{Item: s.itemOf(card.View)}
			if r := card.LastRun; r != nil {
				run := BoardRun{Id: string(r.ID)}
				if r.Kind == application.LastRunListed {
					status := BoardRunStatus(r.Status)
					run.Status = &status
				}
				if c := r.Cause; c != nil {
					run.Cause = &BoardRunCause{Step: nonEmpty(c.Step), Reason: nonEmpty(c.Reason), Summary: nonEmpty(c.Summary)}
				}
				if pr := r.Progress; pr != nil {
					run.Workflow, run.CurrentStep, run.StepsDone, run.StartedAt = &pr.Workflow, nonEmpty(pr.CurrentStep), &pr.StepsDone, &pr.StartedAt
					if pr.StepsTotal > 0 {
						run.StepsTotal = &pr.StepsTotal
					}
				}
				bc.LastRun = &run
			}
			col.Cards = append(col.Cards, bc)
		}
		out.Columns = append(out.Columns, col)
	}
	for _, c := range b.Clients {
		out.Clients = append(out.Clients, ClientCount{Client: c.Client, Cards: c.Cards})
	}
	return GetBoard200JSONResponse(out), nil
}

// nonEmpty is nil for an empty string: the contract writes null for a field the source does not give.
func nonEmpty(v string) *string {
	if v == "" {
		return nil
	}
	return &v
}

func (s *Server) ListMilestones(_ context.Context, req ListMilestonesRequestObject) (ListMilestonesResponseObject, error) {
	repository := req.Owner + "/" + req.Repo
	catalog := s.svc.Catalog
	if catalog == nil {
		catalog = &application.RepositoryCatalog{}
	}
	list, found := catalog.MilestonesOf(repository)
	if !found {
		return nil, &repositoryNotFoundError{Repository: repository}
	}
	out := MilestoneList{Milestones: make([]Milestone, 0, len(list.Milestones)), State: MilestoneListState(list.State)}
	if !list.RefreshedAt.IsZero() {
		at := list.RefreshedAt
		out.RefreshedAt = &at
	}
	now := s.svc.Now()
	for _, m := range list.Milestones {
		state := application.MilestoneOpen
		if m.Closed {
			state = application.MilestoneClosed
		}
		out.Milestones = append(out.Milestones, milestoneOf(application.MilestoneView{
			ID: m.ID, Title: m.Title, DueOn: m.DueOn, State: state, Late: m.Late(now),
		}))
	}
	return ListMilestones200JSONResponse(out), nil
}

func milestoneOf(m application.MilestoneView) Milestone {
	out := Milestone{Id: int64(m.ID), Title: m.Title, State: MilestoneState(m.State), Late: m.Late}
	if !m.DueOn.IsZero() {
		due := m.DueOn
		out.DueOn = &due
	}
	return out
}

func (s *Server) ListClients(ctx context.Context, req ListClientsRequestObject) (ListClientsResponseObject, error) {
	p := req.Params
	q := application.ClientQuery{Q: deref(p.Q), Page: derefInt(p.Page), Limit: derefInt(p.Limit)}
	if p.Show != nil {
		if !p.Show.Valid() {
			return nil, &invalidFilterError{Param: "show"}
		}
		q.Show = application.ClientShow(*p.Show)
	}
	if (p.Page != nil && q.Page < 1) || (p.Limit != nil && (q.Limit < 1 || q.Limit > application.MaxClientLimit)) {
		return nil, &invalidFilterError{Param: "page"}
	}
	page, err := s.svc.Clients(ctx, q)
	if err != nil {
		return nil, err
	}
	out := ClientList{Clients: make([]ClientSummary, 0, len(page.Clients)), Total: page.Total, Page: page.Page, Limit: page.Limit}
	for _, c := range page.Clients {
		summary := ClientSummary{
			Name: c.Name, Favorite: c.Favorite, Repositories: c.Repositories, OpenCards: c.OpenCards,
			AwaitingYou: c.AwaitingYou, FailedRuns24h: c.FailedRuns24h,
		}
		if c.Kind != application.KindUnknown {
			kind := ClientSummaryKind(c.Kind)
			summary.Kind = &kind
		}
		if m := c.NextMilestone; m != nil {
			summary.NextMilestone = &ClientMilestone{
				Repository: m.Repository, Id: int64(m.Milestone.ID), Title: m.Milestone.Title, DueOn: m.Milestone.DueOn, Late: m.Late,
			}
		}
		if !c.LastActivity.IsZero() {
			at := c.LastActivity
			summary.LastActivity = &at
		}
		out.Clients = append(out.Clients, summary)
	}
	return ListClients200JSONResponse(out), nil
}

func (s *Server) AddFavoriteClient(ctx context.Context, req AddFavoriteClientRequestObject) (AddFavoriteClientResponseObject, error) {
	if err := s.svc.AddFavorite(ctx, strings.TrimSpace(req.Owner)); err != nil {
		return nil, err
	}
	return AddFavoriteClient204Response{}, nil
}

func (s *Server) RemoveFavoriteClient(ctx context.Context, req RemoveFavoriteClientRequestObject) (RemoveFavoriteClientResponseObject, error) {
	if err := s.svc.RemoveFavorite(ctx, strings.TrimSpace(req.Owner)); err != nil {
		return nil, err
	}
	return RemoveFavoriteClient204Response{}, nil
}

// boardProblem gives the problem of the errors of this file and of the filters, the cursor and the milestones of the items.
func boardProblem(err error) (Problem, bool) {
	var (
		filter     *invalidFilterError
		cursor     *application.InvalidCursorError
		milestone  *application.MilestoneUnknownError
		repository *repositoryNotFoundError
	)
	switch {
	case asError(err, &filter):
		return problem(http.StatusBadRequest, "invalid-filter", "Invalid filter", ProblemCodeInvalidFilter,
			"A query parameter holds a value the contract does not allow. Check the filters, the page and the limit against api/openapi.yaml."), true
	case asError(err, &cursor):
		return problem(http.StatusBadRequest, "invalid-cursor", "Invalid cursor", ProblemCodeInvalidCursor,
			"The cursor is not one a previous page gave. Read the list again from the first page."), true
	case asError(err, &milestone):
		return problem(http.StatusUnprocessableEntity, "milestone-unknown", "Unknown milestone", ProblemCodeMilestoneUnknown,
			"The milestone is not a milestone of the repository of the item, or the item has no repository. List the milestones with GET /repositories/{owner}/{repo}/milestones."), true
	case asError(err, &repository):
		return problem(http.StatusNotFound, "repository-not-found", "Repository not found", ProblemCodeRepositoryNotFound,
			"The forge lists no such repository. List the repositories with GET /repositories."), true
	}
	return Problem{}, false
}
