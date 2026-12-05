// Package forgejo is the driven adapter of the Forge port over the API v1 of Forgejo. It reads pull requests and the statuses
// of their head commit, and decodes webhooks. It writes nothing: no pull request is opened, commented or merged.
package forgejo

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/gplanchat/susan/internal/projects/application"
)

// pageSize is the largest page that Forgejo serves by default ([api] MAX_RESPONSE_ITEMS is 50).
const pageSize = 50

// Forge reads from one Forgejo server. Repositories are named "owner/name".
type Forge struct {
	BaseURL       string       // for example https://forge.example, without /api/v1
	PublicURL     string       // address of the forge in a browser, for the links; empty means BaseURL
	Token         string       // service token with read:repository, read:issue and read:organization
	WebhookSecret string       // secret of the webhook, to check its signature
	Client        *http.Client // nil means a client with a 10 s timeout
}

type pullJSON struct {
	Number int    `json:"number"`
	State  string `json:"state"`
	Merged bool   `json:"merged"`
	Head   struct {
		Ref string `json:"ref"`
		SHA string `json:"sha"`
	} `json:"head"`
}

type statusJSON struct {
	ID      int64  `json:"id"`
	Status  string `json:"status"`
	Context string `json:"context"`
}

func (f *Forge) PullRequest(ctx context.Context, repository string, number int) (application.PullRequest, error) {
	var p pullJSON
	if err := f.get(ctx, "/repos/"+repository+"/pulls/"+strconv.Itoa(number), nil, &p); err != nil {
		return application.PullRequest{}, err
	}
	return f.withCI(ctx, repository, p)
}

func (f *Forge) OpenPullRequests(ctx context.Context, repository string) ([]application.PullRequest, error) {
	var out []application.PullRequest
	for page := 1; ; page++ {
		var batch []pullJSON
		q := url.Values{"state": {"open"}, "limit": {strconv.Itoa(pageSize)}, "page": {strconv.Itoa(page)}}
		if err := f.get(ctx, "/repos/"+repository+"/pulls", q, &batch); err != nil {
			if f.emptyRepository(ctx, repository, err) {
				return out, nil // no commit yet: no pull request can exist
			}
			return nil, err
		}
		for _, p := range batch {
			pr, err := f.withCI(ctx, repository, p)
			if err != nil {
				return nil, err
			}
			out = append(out, pr)
		}
		if len(batch) < pageSize {
			return out, nil
		}
	}
}

// emptyRepository tells whether the error of the list of the pull requests is the answer of a repository that exists and has no commit
// yet. Forgejo answers 404 to that list for an empty repository, as it does for a repository it does not know or that the token cannot
// see: only the repository itself tells them apart. Any other status, or a repository that cannot be read, keeps the original error.
func (f *Forge) emptyRepository(ctx context.Context, repository string, listErr error) bool {
	var status *StatusError
	if !errors.As(listErr, &status) || status.Status != http.StatusNotFound {
		return false
	}
	var repo struct {
		Empty bool `json:"empty"`
	}
	if err := f.get(ctx, "/repos/"+repository, nil, &repo); err != nil {
		return false
	}
	return repo.Empty
}

func (f *Forge) withCI(ctx context.Context, repository string, p pullJSON) (application.PullRequest, error) {
	pr := application.PullRequest{Repository: repository, Number: p.Number, Branch: p.Head.Ref, Open: p.State == "open", Merged: p.Merged}
	ci, err := f.ci(ctx, repository, p.Head.SHA)
	if err != nil {
		return application.PullRequest{}, err
	}
	pr.CI = ci
	return pr, nil
}

// ci folds the statuses of a commit into one state. The API lists every status a context ever had, and Forgejo 17 lists them
// oldest first by default (checked on a live instance): only the one with the highest id of each context counts, whatever the order. A failure or an error fails the checks, a pending status keeps them pending, and a commit
// with no status yet is pending.
func (f *Forge) ci(ctx context.Context, repository, sha string) (application.CIState, error) {
	if sha == "" {
		return application.CIPending, nil
	}
	type known struct {
		id     int64
		status string
	}
	latest := map[string]known{}
	for page := 1; ; page++ {
		var batch []statusJSON
		q := url.Values{"limit": {strconv.Itoa(pageSize)}, "page": {strconv.Itoa(page)}}
		if err := f.get(ctx, "/repos/"+repository+"/commits/"+sha+"/statuses", q, &batch); err != nil {
			return "", err
		}
		for _, s := range batch {
			if seen, ok := latest[s.Context]; !ok || s.ID > seen.id {
				latest[s.Context] = known{s.ID, s.Status}
			}
		}
		if len(batch) < pageSize {
			break
		}
	}
	if len(latest) == 0 {
		return application.CIPending, nil
	}
	state := application.CIPassed
	for _, s := range latest {
		switch s.status {
		case "failure", "error":
			return application.CIFailed, nil
		case "success", "warning":
		default:
			state = application.CIPending
		}
	}
	return state, nil
}

func (f *Forge) get(ctx context.Context, path string, query url.Values, into any) error {
	u := strings.TrimRight(f.BaseURL, "/") + "/api/v1" + path
	if len(query) > 0 {
		u += "?" + query.Encode()
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return &RequestError{Op: "build the request", Err: err}
	}
	req.Header.Set("Accept", "application/json")
	if f.Token != "" {
		req.Header.Set("Authorization", "token "+f.Token)
	}
	client := f.Client
	if client == nil {
		client = &http.Client{Timeout: 10 * time.Second}
	}
	resp, err := client.Do(req)
	if err != nil {
		return &RequestError{Op: "call the forge", Err: err}
	}
	defer resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		return &StatusError{Status: resp.StatusCode}
	}
	if err := json.NewDecoder(resp.Body).Decode(into); err != nil {
		return &RequestError{Op: "decode the answer", Err: err}
	}
	return nil
}
