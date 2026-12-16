package forgejo

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/gplanchat/susan/internal/operator/application"
)

// Observations of task 1.1 (change dashboard-merge-and-deploy), made on 2026-11-26 against a local Forgejo 17.0.1
// (GET /api/v1/version: 17.0.1+gitea-1.22.0, image codeberg.org/forgejo/forgejo:17.0.1), with a token of scope
// write:repository only, in a scratch repository whose default branch is main. The mapping of each refusal to an error of
// the Forge port follows these answers. Bodies are quoted as the forge sent them; "url" is always the swagger link.
//
// GET /repos/{repo}/pulls/{n}
//   - Right after the push and the creation: 200, head.sha is the pushed commit and mergeable is true at once; the same
//     3 s later. mergeable says "no conflict", not "fast-forward possible": a pull request whose base main moved
//     (diverging) still reads mergeable true once checked.
//   - After main moves or a refused merge, the forge checks the open pull requests again in the background: for about
//     2 s, mergeable reads false, then true again.
//   - Once merged: merged true, state "closed", merge_commit_sha equal to the head (fast-forward), mergeable true or false.
//
// POST /repos/{repo}/pulls/{n}/merge {"Do":"fast-forward-only","head_commit_id":...,"delete_branch_after_merge":...}
//   - Right head_commit_id, main an ancestor of the head: 200, empty body. The merged commit is read afterwards from
//     merge_commit_sha of GET /repos/{repo}/pulls/{n}; main is then at the head. It also succeeds when sent at once
//     after the creation, after a push to the branch, or after a fast-forward of main to an ancestor of the head.
//   - Wrong head_commit_id (another sha, or the head of main): 409 {"message":"head out of date"}.
//   - main moved after the check of the forge and before its push (two merges at once): a 409 with another message,
//     seen in the trial of task 7.4; it reads as a diverging main.
//   - main moved after the branch was based on it (diverging): 500
//     {"message":"Merge DivergingFastForwardOnly Error: exit status 128: hint: Diverging branches can't be
//     fast-forwarded, ...fatal: Not possible to fast-forward, aborting.\n\n"}. The status is 500, so the error is told
//     apart by the prefix "Merge DivergingFastForwardOnly".
//   - Sent while the forge checks the pull request again (mergeable false, see above): 405
//     {"message":"Please try again later"}. A retry once mergeable reads true gets the real answer.
//   - Fast-forward disabled in the repository settings (PATCH /repos/{repo} {"allow_fast_forward_only_merge":false}):
//     405 {"message":"fast-forward-only is not an allowed merge style for this repository"}.
//   - A second merge of a merged pull request: 405 {"message":""}.
//   - Unknown pull request: 404 {"message":"GetPullRequestByIndex","errors":["pull request does not exist [...]"]}.
//   - delete_branch_after_merge true: GET /repos/{repo}/branches/{branch} then answers 404 {"message":"The target
//     couldn't be found.","errors":["branch does not exist [name: ...]"]}; false keeps the branch (200).
//
// GET /repos/{repo}/compare/main...{sha}
//   - A commit on main: 200, total_commits 0, commits []. After a merge, the merged head reads total_commits 0 too.
//   - A commit one ahead of main: 200, total_commits 1, commits [that sha].
//   - An unknown sha: 404 {"message":"The target couldn't be found.","errors":["could not find '<sha>' to be a commit,
//     branch or tag in the head repository <repo>"]}.
//
// POST /repos/{repo}/pulls {"head":...,"base":"main","title":...}
//   - A branch one commit ahead: 201 with number, head.sha, head.ref, mergeable true, state "open".
//   - A branch with no commit of its own (at the head of main): 201 as well; the forge opens the pull request.
//   - In a repository created empty, sent in the same second as the first push: 404 {"message":"The target couldn't be
//     found.","errors":[]} (pull requests not yet enabled); 201 three seconds later. A project repository is never empty.
//
// GET /repos/{repo}/pulls?state=open lists number, head.ref and base.ref of each open pull request; GET /repos/{repo}
// gives default_branch and allow_fast_forward_only_merge.

// Merger opens, reads and merges the pull requests of a project on the forge, with the token of that project.
type Merger struct {
	BaseURL string
	Client  *http.Client
}

var _ application.MergeForge = (*Merger)(nil)

// pull is the part of a pull request of Forgejo that the operator reads.
type pull struct {
	Number         int    `json:"number"`
	Mergeable      bool   `json:"mergeable"`
	Merged         bool   `json:"merged"`
	MergeCommitSHA string `json:"merge_commit_sha"`
	Head           struct {
		Ref string `json:"ref"`
		SHA string `json:"sha"`
	} `json:"head"`
	Base struct {
		Ref string `json:"ref"`
	} `json:"base"`
}

func (p pull) request() application.MergeRequest {
	return application.MergeRequest{Number: p.Number, Head: p.Head.SHA, HeadBranch: p.Head.Ref, Base: p.Base.Ref,
		Settled: p.Mergeable || p.Merged}
}

// refusal is a status other than 2xx with the message of the forge.
type refusal struct {
	status  int
	message string
}

// call sends a JSON request with the token of the project. A 2xx answer is decoded into out; any other status is
// returned as a refusal, a call that does not complete as ForgeUnavailableError.
func (m *Merger) call(ctx context.Context, token, method, path string, body, out any) (*refusal, error) {
	var payload bytes.Buffer
	if body != nil {
		if err := json.NewEncoder(&payload).Encode(body); err != nil {
			return nil, &application.ForgeUnavailableError{Err: err}
		}
	}
	req, err := http.NewRequestWithContext(ctx, method, m.BaseURL+"/api/v1"+path, &payload)
	if err != nil {
		return nil, &application.ForgeUnavailableError{Err: err}
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "token "+token)
	client := m.Client
	if client == nil {
		client = &http.Client{Timeout: 10 * time.Second}
	}
	res, err := client.Do(req)
	if err != nil {
		return nil, &application.ForgeUnavailableError{Err: err}
	}
	defer res.Body.Close()
	if res.StatusCode/100 != 2 {
		var msg struct {
			Message string `json:"message"`
		}
		_ = json.NewDecoder(res.Body).Decode(&msg) // ponytail: an unreadable body only loses the message
		return &refusal{status: res.StatusCode, message: msg.Message}, nil
	}
	if out != nil {
		if err := json.NewDecoder(res.Body).Decode(out); err != nil {
			return nil, &application.ForgeUnavailableError{Err: err}
		}
	}
	return nil, nil
}

// Merged reads GET /repos/{repo}/compare/{base}...{commit}: no commit ahead means commit is on base.
func (m *Merger) Merged(ctx context.Context, repo, token, base, commit string) (bool, error) {
	var cmp struct {
		TotalCommits int `json:"total_commits"`
	}
	ref, err := m.call(ctx, token, http.MethodGet, "/repos/"+repo+"/compare/"+base+"..."+commit, nil, &cmp)
	if err != nil {
		return false, err
	}
	if ref != nil {
		return false, &application.ForgeRefusedError{Status: ref.status}
	}
	return cmp.TotalCommits == 0, nil
}

// Open returns the open pull request of branch into base, else creates it.
func (m *Merger) Open(ctx context.Context, repo, token, branch, base string) (application.MergeRequest, error) {
	var list []pull
	ref, err := m.call(ctx, token, http.MethodGet, "/repos/"+repo+"/pulls?state=open", nil, &list)
	if err != nil {
		return application.MergeRequest{}, err
	}
	if ref != nil {
		return application.MergeRequest{}, &application.ForgeRefusedError{Status: ref.status}
	}
	for _, p := range list {
		if p.Head.Ref == branch && p.Base.Ref == base {
			return p.request(), nil
		}
	}
	var p pull
	body := map[string]string{"head": branch, "base": base, "title": branch}
	ref, err = m.call(ctx, token, http.MethodPost, "/repos/"+repo+"/pulls", body, &p)
	if err != nil {
		return application.MergeRequest{}, err
	}
	if ref != nil {
		return application.MergeRequest{}, &application.ForgeRefusedError{Status: ref.status}
	}
	return p.request(), nil
}

func (m *Merger) get(ctx context.Context, repo, token string, number int) (pull, error) {
	var p pull
	ref, err := m.call(ctx, token, http.MethodGet, "/repos/"+repo+"/pulls/"+strconv.Itoa(number), nil, &p)
	if err != nil {
		return pull{}, err
	}
	if ref != nil {
		if ref.status == http.StatusNotFound {
			return pull{}, &application.MergeRequestNotFoundError{Number: number}
		}
		return pull{}, &application.ForgeRefusedError{Status: ref.status}
	}
	return p, nil
}

// Get reads GET /repos/{repo}/pulls/{n}.
func (m *Merger) Get(ctx context.Context, repo, token string, number int) (application.MergeRequest, error) {
	p, err := m.get(ctx, repo, token, number)
	if err != nil {
		return application.MergeRequest{}, err
	}
	return p.request(), nil
}

// Merge fast-forwards the base of the pull request to commit and returns merge_commit_sha, read afterwards since the
// forge answers the merge with an empty body. Each refusal maps to an error after the answers recorded above.
func (m *Merger) Merge(ctx context.Context, repo, token string, number int, commit string, deleteBranch bool) (string, error) {
	body := map[string]any{"Do": "fast-forward-only", "head_commit_id": commit, "delete_branch_after_merge": deleteBranch}
	ref, err := m.call(ctx, token, http.MethodPost, "/repos/"+repo+"/pulls/"+strconv.Itoa(number)+"/merge", body, nil)
	if err != nil {
		return "", err
	}
	if ref != nil {
		refused := &application.ForgeRefusedError{Status: ref.status}
		switch {
		case ref.status == http.StatusConflict && ref.message == "head out of date":
			return "", &application.HeadMovedError{}
		case ref.status == http.StatusConflict:
			// main moved between the check of the forge and its push, for example under another merge.
			return "", &application.NotFastForwardError{}
		case ref.status == http.StatusInternalServerError && strings.HasPrefix(ref.message, "Merge DivergingFastForwardOnly"):
			return "", &application.NotFastForwardError{}
		case ref.status == http.StatusMethodNotAllowed && ref.message == "Please try again later":
			return "", &application.MergeCheckingError{Err: refused}
		case ref.status == http.StatusNotFound:
			return "", &application.MergeRequestNotFoundError{Number: number}
		}
		return "", refused
	}
	p, err := m.get(ctx, repo, token, number)
	if err != nil {
		return "", err
	}
	return p.MergeCommitSHA, nil
}

// DefaultBranch reads default_branch of GET /repos/{repo}.
func (m *Merger) DefaultBranch(ctx context.Context, repo, token string) (string, error) {
	var r struct {
		DefaultBranch string `json:"default_branch"`
	}
	ref, err := m.call(ctx, token, http.MethodGet, "/repos/"+repo, nil, &r)
	if err != nil {
		return "", err
	}
	if ref != nil {
		return "", &application.ForgeRefusedError{Status: ref.status}
	}
	return r.DefaultBranch, nil
}
