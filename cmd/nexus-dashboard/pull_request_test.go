package main

import (
	"context"
	"errors"
	"testing"

	"github.com/gplanchat/susan/cmd/nexus-dashboard/operatorclient"
	"github.com/gplanchat/susan/internal/projects/ui/httpapi"
)

type fakePullOperator struct {
	got operatorclient.PullRequestRequest
	err error
}

func (f *fakePullOperator) OpenPullRequest(_ context.Context, req operatorclient.PullRequestRequest) (operatorclient.OpenedPullRequest, error) {
	f.got = req
	return operatorclient.OpenedPullRequest{Number: 7, URL: "u", Created: true}, f.err
}

func TestAnOpenedPullRequestIsReadAgainFromTheForgeAtOnce(t *testing.T) {
	op := &fakePullOperator{}
	var refreshed []string
	opener := pullRequestOpener{op: op, refresh: func(_ context.Context, repository string) error {
		refreshed = append(refreshed, repository)
		return errors.New("forge down") // logged: the pull request is open all the same
	}}
	got, err := opener.OpenPullRequest(context.Background(), httpapi.PullRequestOrder{Repository: "acme/shop", Head: "feat/cart", Change: "feat-cart"})
	if err != nil || got != (httpapi.OpenedPullRequest{Number: 7, Url: "u", Created: true}) {
		t.Fatalf("got %+v, %v", got, err)
	}
	if op.got.Head != "feat/cart" || len(refreshed) != 1 || refreshed[0] != "acme/shop" {
		t.Fatalf("asked %+v, refreshed %v", op.got, refreshed)
	}

	op.err = errors.New("refused")
	refreshed = nil
	if _, err := opener.OpenPullRequest(context.Background(), httpapi.PullRequestOrder{Repository: "acme/shop"}); err == nil || len(refreshed) != 0 {
		t.Fatalf("a refusal: %v, refreshed %v", err, refreshed)
	}
}
