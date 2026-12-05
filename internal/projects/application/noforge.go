package application

import "context"

// NoForge is the forge of a dashboard started without one, as on a workstation: it follows no pull request, and no webhook
// can be authentic, so each one is refused.
type NoForge struct{}

var _ Forge = NoForge{}

func (NoForge) PullRequest(_ context.Context, repository string, _ int) (PullRequest, error) {
	return PullRequest{}, &ForgeNotConfiguredError{Repository: repository}
}

func (NoForge) OpenPullRequests(context.Context, string) ([]PullRequest, error) { return nil, nil }

func (NoForge) Decode(w Webhook) (WebhookNotice, bool, error) {
	return WebhookNotice{}, false, &InvalidWebhookError{Delivery: w.Delivery}
}
