package httpapi

import (
	"context"
	"errors"
	"net/http"

	"github.com/gplanchat/susan/internal/projects/application"
	"github.com/gplanchat/susan/internal/projects/domain"
)

// PullRequestOrder asks for the pull request of the build branch Head of a change into Base, in a repository of the cluster
// forge. Item and Link name the card it comes from.
type PullRequestOrder struct{ Repository, Head, Base, Change, Item, Link string }

// PullRequestOpener has the pull request of an order opened, or returns the one already open. Its errors carry a refusal
// (application.OperatorRefusal) for the person.
type PullRequestOpener interface {
	OpenPullRequest(ctx context.Context, order PullRequestOrder) (OpenedPullRequest, error)
}

// pullRequestError marks an error of the opening of a pull request, so that its refusal gives its problem.
type pullRequestError struct{ err error }

func (*pullRequestError) Error() string   { return "The pull request of the item was not opened." }
func (e *pullRequestError) Unwrap() error { return e.err }

func (s *Server) OpenItemPullRequest(ctx context.Context, req OpenItemPullRequestRequestObject) (OpenItemPullRequestResponseObject, error) {
	if s.PullRequests == nil {
		return nil, &pullRequestError{err: &pullRequestsUnavailableError{}}
	}
	v, _, err := s.svc.GetItem(ctx, domain.ItemID(req.Id))
	if err != nil {
		return nil, err
	}
	// The head is the build branch the progress found, the one the stage « Pull request à ouvrir » reads; the build branch
	// of the periodic read of the forge stands in when the progress is not known.
	order := PullRequestOrder{Repository: v.Repository, Change: v.Item.Change(), Item: req.Id}
	known := v.Progress != nil && v.Progress.Known
	if known {
		order.Head = v.Progress.ChangeBranch
	}
	if v.Branch != nil {
		order.Base = v.Branch.DefaultBranch
		if !known {
			order.Head = v.Branch.Name
		}
	}
	if order.Repository == "" || order.Change == "" || order.Head == "" {
		return nil, &pullRequestError{err: &pullRequestNotReadyError{}}
	}
	if base := s.svc.Settings.BaseURL; base != "" {
		order.Link = base + "/board"
	}
	got, err := s.PullRequests.OpenPullRequest(ctx, order)
	if err != nil {
		return nil, &pullRequestError{err: err}
	}
	if got.Created {
		return OpenItemPullRequest201JSONResponse(got), nil
	}
	return OpenItemPullRequest200JSONResponse(got), nil
}

// pullRequestsUnavailableError means the server was built without an opener of pull requests.
type pullRequestsUnavailableError struct{}

func (*pullRequestsUnavailableError) Error() string {
	return "The dashboard has no opener of pull requests."
}

func (*pullRequestsUnavailableError) Refusal() (code, title, hint string) {
	return "pull_requests_unavailable", "Le tableau de bord ne peut pas ouvrir de pull request",
		"Il n'est relié à aucun opérateur. Ouvrez la pull request sur la forge, ou demandez à l'administrateur de configurer l'opérateur du tableau de bord."
}

// pullRequestNotReadyError means the item has no change, no repository of the cluster forge, or no build branch found.
type pullRequestNotReadyError struct{}

func (*pullRequestNotReadyError) Error() string {
	return "The item has no change, repository or build branch to open a pull request from."
}

func (*pullRequestNotReadyError) Refusal() (code, title, hint string) {
	return "pull_request_not_ready", "La carte n'a pas encore de branche de build sur la forge",
		"Il faut un change, un dépôt de la forge du cluster et la branche de build que l'application du change pousse. Attendez la fin du run d'application, rechargez la page, puis relancez."
}

// pullRequestProblem gives the problem of an error of the opening of a pull request, from the code of its refusal.
func pullRequestProblem(err error) Problem {
	var refused application.OperatorRefusal
	code := ""
	if errors.As(err, &refused) {
		code, _, _ = refused.Refusal()
	}
	var p Problem
	switch code {
	case "pull_requests_unavailable":
		p = problem(http.StatusServiceUnavailable, "pull-requests-unavailable", "Pull requests unavailable", ProblemCodePullRequestsUnavailable,
			"The dashboard has no operator to open pull requests.")
	case "pull_request_not_ready":
		p = problem(http.StatusConflict, "pull-request-not-ready", "Pull request not ready", ProblemCodePullRequestNotReady,
			"The item has no change, no repository of the cluster forge, or no build branch found on the forge.")
	default:
		p = problem(http.StatusBadGateway, "pull-request-refused", "Pull request refused", ProblemCodePullRequestRefused,
			"The operator refused to open the pull request or did not answer. The refusal says why.")
	}
	withRefusal(&p, err)
	return p
}
