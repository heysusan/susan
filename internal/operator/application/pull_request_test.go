package application_test

import (
	"context"
	"errors"
	"testing"

	"github.com/gplanchat/susan/internal/operator/application"
)

type recordingPulls struct {
	got []application.PullRequestRequest
}

func (r *recordingPulls) OpenPullRequest(_ context.Context, req application.PullRequestRequest) (application.OpenedPullRequest, error) {
	r.got = append(r.got, req)
	return application.OpenedPullRequest{Number: 1, Created: true}, nil
}

func TestOpenPullRequestChecksTheRequestBeforeTheForge(t *testing.T) {
	ok := application.PullRequestRequest{Repository: "acme/shop", Head: "feat/cart", Change: "feat-cart"}
	for name, c := range map[string]struct {
		edit func(*application.PullRequestRequest)
		want any
	}{
		"external repository":   {func(r *application.PullRequestRequest) { r.Repository = "github.com:acme/shop" }, new(*application.RepositoryExternalError)},
		"no head":               {func(r *application.PullRequestRequest) { r.Head = "" }, new(*application.InvalidPullRequestError)},
		"head leaving the path": {func(r *application.PullRequestRequest) { r.Head = "../x" }, new(*application.InvalidPullRequestError)},
		"change with a slash":   {func(r *application.PullRequestRequest) { r.Change = "a/b" }, new(*application.InvalidPullRequestError)},
	} {
		t.Run(name, func(t *testing.T) {
			forge := &recordingPulls{}
			req := ok
			c.edit(&req)
			_, err := (&application.Preparer{PullRequests: forge}).OpenPullRequest(context.Background(), req)
			if err == nil || !errors.As(err, c.want) || len(forge.got) != 0 {
				t.Fatalf("error = %v, forge called %d times", err, len(forge.got))
			}
		})
	}
	forge := &recordingPulls{}
	if _, err := (&application.Preparer{PullRequests: forge}).OpenPullRequest(context.Background(), ok); err != nil || len(forge.got) != 1 {
		t.Fatalf("valid request: %v, %d calls", err, len(forge.got))
	}
	if _, err := (&application.Preparer{}).OpenPullRequest(context.Background(), ok); !errors.As(err, new(*application.PullRequestsDisabledError)) {
		t.Fatalf("without forge: %v", err)
	}
}

func TestPullRequestTitle(t *testing.T) {
	for proposal, want := range map[string]string{
		"# Cart checkout\n\n## Why\n": "Cart checkout",
		"## Why\n\nNo title.\n":       "feat-cart",
		"":                            "feat-cart",
	} {
		if got := application.PullRequestTitle("feat-cart", []byte(proposal)); got != want {
			t.Errorf("title of %q = %q, want %q", proposal, got, want)
		}
	}
}
