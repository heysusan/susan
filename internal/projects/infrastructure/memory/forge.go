package memory

import (
	"context"
	"encoding/json"
	"sort"
	"sync"

	"github.com/gplanchat/susan/internal/projects/application"
)

// Forge is an in-memory application.Forge. It stands for a second forge in the contract suite and serves the tests of the
// application. A delivery is authentic when its signature is "valid"; its body is the JSON of the pull request.
type Forge struct {
	mu  sync.Mutex
	prs map[prID]application.PullRequest
}

type prID struct {
	repository string
	number     int
}

var _ application.Forge = (*Forge)(nil)

func NewForge() *Forge { return &Forge{prs: map[prID]application.PullRequest{}} }

// Seed makes the forge report this pull request.
func (f *Forge) Seed(pr application.PullRequest) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.prs[prID{pr.Repository, pr.Number}] = pr
}

// Delivery is an authentic delivery that announces the pull request, without its checks.
func (f *Forge) Delivery(pr application.PullRequest) application.Webhook {
	pr.CI = application.CIUnknown
	body, _ := json.Marshal(pr)
	return application.Webhook{Event: "pull_request", Delivery: "mem-1", Signature: "valid", Body: body}
}

func (f *Forge) PullRequest(_ context.Context, repository string, number int) (application.PullRequest, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	pr, ok := f.prs[prID{repository, number}]
	if !ok {
		return application.PullRequest{}, &NotFoundError{Repository: repository, Number: number}
	}
	return pr, nil
}

func (f *Forge) OpenPullRequests(_ context.Context, repository string) ([]application.PullRequest, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []application.PullRequest
	for id, pr := range f.prs {
		if id.repository == repository && pr.Open {
			out = append(out, pr)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Number < out[j].Number })
	return out, nil
}

func (f *Forge) Decode(w application.Webhook) (application.WebhookNotice, bool, error) {
	if w.Signature != "valid" {
		return application.WebhookNotice{}, false, &application.InvalidWebhookError{Delivery: w.Delivery}
	}
	var pr application.PullRequest
	if err := json.Unmarshal(w.Body, &pr); err != nil {
		return application.WebhookNotice{}, false, &NotFoundError{}
	}
	return application.WebhookNotice{Repository: pr.Repository, PullRequest: &pr}, true, nil
}

// NotFoundError means the forge has no such pull request.
type NotFoundError struct {
	Repository string
	Number     int
}

func (*NotFoundError) Error() string { return "The forge has no such pull request." }
