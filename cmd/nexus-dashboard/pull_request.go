package main

import (
	"context"
	"log/slog"

	"github.com/gplanchat/susan/cmd/nexus-dashboard/operatorclient"
	"github.com/gplanchat/susan/internal/projects/ui/httpapi"
)

// pullRequestOpener has the operator open the pull request of a build branch, then reads the pull requests of the repository
// again, so the card moves to « En revue » without waiting for the next read of the forge.
type pullRequestOpener struct {
	op interface {
		OpenPullRequest(ctx context.Context, req operatorclient.PullRequestRequest) (operatorclient.OpenedPullRequest, error)
	}
	refresh func(ctx context.Context, repository string) error
	log     *slog.Logger
}

func (o pullRequestOpener) OpenPullRequest(ctx context.Context, order httpapi.PullRequestOrder) (httpapi.OpenedPullRequest, error) {
	got, err := o.op.OpenPullRequest(ctx, operatorclient.PullRequestRequest{
		Repository: order.Repository, Head: order.Head, Base: order.Base, Change: order.Change, Item: order.Item, Link: order.Link,
	})
	if err != nil {
		return httpapi.OpenedPullRequest{}, err
	}
	if err := o.refresh(ctx, order.Repository); err != nil && o.log != nil {
		// the pull request is open; the periodic read of the forge catches it up
		o.log.WarnContext(ctx, "pull requests not read again after an opening", "repository", order.Repository, "error", err)
	}
	return httpapi.OpenedPullRequest{Number: got.Number, Url: got.URL, Created: got.Created}, nil
}
