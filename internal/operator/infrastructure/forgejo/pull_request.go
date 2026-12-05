package forgejo

import (
	"context"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/gplanchat/susan/internal/operator/application"
)

type pullJSON struct {
	Number  int    `json:"number"`
	HTMLURL string `json:"html_url"`
	Head    struct {
		Ref string `json:"ref"`
	} `json:"head"`
	Base struct {
		Ref string `json:"ref"`
	} `json:"base"`
}

// OpenPullRequest opens the pull request of req.Head into req.Base, the default branch when empty, as the account of the admin
// token: it reads the repository, the head branch, the open pull requests (an open one of the head into the base is returned),
// and the comparison of the two branches, then POST /repos/{r}/pulls. Its title is the first level-one heading of
// openspec/changes/<change>/proposal.md on the head branch, else the change name.
func (a *Admin) OpenPullRequest(ctx context.Context, req application.PullRequestRequest) (application.OpenedPullRequest, error) {
	var repo struct {
		FullName      string `json:"full_name"`
		DefaultBranch string `json:"default_branch"`
	}
	status, err := a.call(ctx, "repository", http.MethodGet, "/repos/"+escapeRepository(req.Repository), nil, &repo)
	if err == nil && status == http.StatusNotFound {
		return application.OpenedPullRequest{}, &application.RepositoryUnknownError{Repository: req.Repository}
	}
	if err := expect("repository", status, err, http.StatusOK); err != nil {
		return application.OpenedPullRequest{}, err
	}
	if repo.FullName == "" {
		repo.FullName = req.Repository
	}
	base := req.Base
	if base == "" {
		base = repo.DefaultBranch
	}
	path := "/repos/" + escapeRepository(repo.FullName)

	status, err = a.call(ctx, "branch", http.MethodGet, path+"/branches/"+escapeRef(req.Head), nil, nil)
	if err == nil && status == http.StatusNotFound {
		return application.OpenedPullRequest{}, &application.BranchMissingError{Repository: repo.FullName, Branch: req.Head}
	}
	if err := expect("branch", status, err, http.StatusOK); err != nil {
		return application.OpenedPullRequest{}, err
	}
	if open, found, err := a.openPullRequest(ctx, path, req.Head, base); err != nil || found {
		return open, err
	}
	var compare struct {
		TotalCommits int `json:"total_commits"`
	}
	status, err = a.call(ctx, "compare", http.MethodGet, path+"/compare/"+escapeRef(base)+"..."+escapeRef(req.Head)+"?files=false&verification=false", nil, &compare)
	if err := expect("compare", status, err, http.StatusOK); err != nil {
		return application.OpenedPullRequest{}, err
	}
	if compare.TotalCommits == 0 {
		return application.OpenedPullRequest{}, &application.NothingToMergeError{Repository: repo.FullName, Head: req.Head, Base: base}
	}

	src := &contentsSource{ctx: ctx, admin: a, repository: repo.FullName, ref: req.Head, shas: map[string]string{}}
	proposal, _, err := src.File("openspec/changes/" + req.Change + "/proposal.md")
	if err != nil {
		return application.OpenedPullRequest{}, err
	}
	var created pullJSON
	status, err = a.call(ctx, "pull", http.MethodPost, path+"/pulls", map[string]string{
		"head": req.Head, "base": base, "title": application.PullRequestTitle(req.Change, proposal), "body": application.PullRequestBody(req),
	}, &created)
	if err == nil && status == http.StatusConflict {
		// opened meanwhile by another call: return that one
		if open, found, err := a.openPullRequest(ctx, path, req.Head, base); err != nil || found {
			return open, err
		}
	}
	if err := expect("pull", status, err, http.StatusCreated); err != nil {
		return application.OpenedPullRequest{}, err
	}
	return application.OpenedPullRequest{Number: created.Number, URL: created.HTMLURL, Created: true}, nil
}

// openPullRequest finds the open pull request of head into base, page after page.
func (a *Admin) openPullRequest(ctx context.Context, path, head, base string) (application.OpenedPullRequest, bool, error) {
	const limit = 50 // the largest page Forgejo serves by default
	for page := 1; ; page++ {
		var batch []pullJSON
		q := url.Values{"state": {"open"}, "limit": {strconv.Itoa(limit)}, "page": {strconv.Itoa(page)}}
		status, err := a.call(ctx, "pull", http.MethodGet, path+"/pulls?"+q.Encode(), nil, &batch)
		if err := expect("pull", status, err, http.StatusOK); err != nil {
			return application.OpenedPullRequest{}, false, err
		}
		for _, p := range batch {
			if p.Head.Ref == head && p.Base.Ref == base {
				return application.OpenedPullRequest{Number: p.Number, URL: p.HTMLURL}, true, nil
			}
		}
		if len(batch) < limit {
			return application.OpenedPullRequest{}, false, nil
		}
	}
}

// escapeRef escapes each segment of a branch name and keeps its slashes, as the routes of Forgejo read them.
func escapeRef(ref string) string {
	parts := strings.Split(ref, "/")
	for i, p := range parts {
		parts[i] = url.PathEscape(p)
	}
	return strings.Join(parts, "/")
}
