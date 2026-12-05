package application

import (
	"context"
	"strings"

	"github.com/gplanchat/susan/internal/operator/domain"
)

// PullRequestRequest asks for the pull request of the build branch Head of a change into Base, in a repository of the forge
// of the cluster. An empty Base is the default branch of the repository. Item and Link name the card of the dashboard the
// pull request comes from; both may be empty.
type PullRequestRequest struct {
	Repository, Head, Base string
	Change, Item, Link     string
}

// OpenedPullRequest is the open pull request of a branch: Created is false when it was already open.
type OpenedPullRequest struct {
	Number  int
	URL     string
	Created bool
}

// PullRequestForge opens the pull request of a request as the account of the operator, after checking that the repository
// and the branch exist, that the branch has commits the base does not hold, and that no pull request of the branch into the
// base is open already (that one is returned).
type PullRequestForge interface {
	OpenPullRequest(ctx context.Context, req PullRequestRequest) (OpenedPullRequest, error)
}

// OpenPullRequest checks the request and has the forge open its pull request.
func (p *Preparer) OpenPullRequest(ctx context.Context, req PullRequestRequest) (OpenedPullRequest, error) {
	if p.PullRequests == nil {
		return OpenedPullRequest{}, &PullRequestsDisabledError{}
	}
	repository, err := domain.ParseRepository(req.Repository)
	if err != nil {
		return OpenedPullRequest{}, err
	}
	if repository.External() {
		return OpenedPullRequest{}, &RepositoryExternalError{Repository: req.Repository}
	}
	if !validRef(req.Head) || (req.Base != "" && !validRef(req.Base)) || !validChange(req.Change) || strings.ContainsAny(req.Item, "\r\n") {
		return OpenedPullRequest{}, &InvalidPullRequestError{}
	}
	req.Repository = repository.String()
	return p.PullRequests.OpenPullRequest(ctx, req)
}

// validRef refuses what git refuses in a branch name and could leave the path of a call.
func validRef(ref string) bool {
	return ref != "" && len(ref) <= 255 && !strings.Contains(ref, "..") && !strings.ContainsAny(ref, " ~^:?*[\\\x00\r\n") &&
		!strings.HasPrefix(ref, "/") && !strings.HasSuffix(ref, "/")
}

// validChange accepts a change name: lower case letters, digits and dashes, the folder of openspec/changes it names.
func validChange(change string) bool {
	if change == "" || len(change) > 128 {
		return false
	}
	for _, c := range change {
		if (c < 'a' || c > 'z') && (c < '0' || c > '9') && c != '-' {
			return false
		}
	}
	return true
}

// PullRequestTitle is the first level-one heading of the proposal of the change, else the change name.
func PullRequestTitle(change string, proposal []byte) string {
	for line := range strings.SplitSeq(string(proposal), "\n") {
		if title, ok := strings.CutPrefix(strings.TrimRight(line, "\r"), "# "); ok && strings.TrimSpace(title) != "" {
			return strings.TrimSpace(title)
		}
	}
	return change
}

// PullRequestBody is the description of the pull request of a change.
func PullRequestBody(req PullRequestRequest) string {
	var b strings.Builder
	b.WriteString("Change `" + req.Change + "`, branch `" + req.Head + "`.\n")
	if req.Item != "" {
		b.WriteString("\nItem `" + req.Item + "` of the board")
		if req.Link != "" {
			b.WriteString(": " + req.Link)
		}
		b.WriteString(".\n")
	}
	b.WriteString("\nOpened from the board once every task of the change was done.\n")
	return b.String()
}

// PullRequestsDisabledError means the operator cannot open pull requests: it has no admin token of the forge.
type PullRequestsDisabledError struct{}

func (*PullRequestsDisabledError) Error() string {
	return "The opening of pull requests is off on this operator."
}

// InvalidPullRequestError means the request names no valid branch or change.
type InvalidPullRequestError struct{}

func (*InvalidPullRequestError) Error() string {
	return "The pull request needs a valid head branch and change name."
}

// BranchMissingError means the repository holds no branch of this name. Nothing is opened.
type BranchMissingError struct{ Repository, Branch string }

func (*BranchMissingError) Error() string { return "The repository holds no branch of this name." }

// NothingToMergeError means the head branch has no commit the base branch does not hold. Nothing is opened.
type NothingToMergeError struct{ Repository, Head, Base string }

func (*NothingToMergeError) Error() string {
	return "The head branch has no commit that the base branch does not hold."
}
