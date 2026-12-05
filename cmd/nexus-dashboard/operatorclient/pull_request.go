package operatorclient

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
)

// PullRequestRequest asks the operator for the pull request of the build branch Head into Base (the default branch when
// empty) of a repository "owner/name" of the cluster forge.
type PullRequestRequest struct{ Repository, Head, Base, Change, Item, Link string }

// OpenedPullRequest is the pull request the operator opened, or the one already open (Created false).
type OpenedPullRequest struct {
	Number  int
	URL     string
	Created bool
}

// OpenPullRequest asks the operator to open the pull request of a build branch, as the account of its forge token: the
// token of the dashboard only reads the forge.
func (c *Client) OpenPullRequest(ctx context.Context, req PullRequestRequest) (OpenedPullRequest, error) {
	body := struct {
		Head   string `json:"head"`
		Base   string `json:"base,omitempty"`
		Change string `json:"change"`
		Item   string `json:"item,omitempty"`
		Link   string `json:"link,omitempty"`
	}{req.Head, req.Base, req.Change, req.Item, req.Link}
	owner, name, _ := strings.Cut(req.Repository, "/")
	status, raw, err := c.do(ctx, http.MethodPost, "/v1/repositories/"+url.PathEscape(owner)+"/"+url.PathEscape(name)+"/pulls", body)
	if err != nil {
		return OpenedPullRequest{}, &PullRequestUnansweredError{Repository: req.Repository, Err: err}
	}
	if status != http.StatusOK && status != http.StatusCreated {
		return OpenedPullRequest{}, refusal(status, raw)
	}
	var out struct {
		Number  int    `json:"number"`
		URL     string `json:"url"`
		Created bool   `json:"created"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return OpenedPullRequest{}, &DecodeError{Err: err}
	}
	return OpenedPullRequest{Number: out.Number, URL: out.URL, Created: out.Created}, nil
}

// PullRequestUnansweredError means the operator did not answer the opening of a pull request; the cause says how.
type PullRequestUnansweredError struct {
	Repository string
	Err        error
}

func (*PullRequestUnansweredError) Error() string {
	return "The operator did not answer the opening of the pull request."
}
func (e *PullRequestUnansweredError) Unwrap() error { return e.Err }

func (e *PullRequestUnansweredError) Refusal() (code, title, hint string) {
	return "pull_request_unanswered",
		"L'opérateur n'a pas répondu à l'ouverture de la pull request du dépôt « " + e.Repository + " »",
		"La pull request a pu s'ouvrir ou non : rechargez la page pour voir l'état de la carte avant de relancer. Si l'opérateur ne répond toujours pas, vérifiez qu'il tourne."
}
