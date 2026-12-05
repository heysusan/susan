package application_test

import (
	"context"
	"errors"
	"testing"

	"github.com/gplanchat/susan/internal/projects/application"
)

// Without a forge, nothing is followed and every webhook is refused: no delivery can be authentic.
func TestNoForgeFollowsNothingAndRefusesEveryWebhook(t *testing.T) {
	var f application.Forge = application.NoForge{}
	if prs, err := f.OpenPullRequests(context.Background(), "o/r"); err != nil || len(prs) != 0 {
		t.Fatalf("PR ouvertes : %v, %v", prs, err)
	}
	_, err := f.PullRequest(context.Background(), "o/r", 1)
	var missing *application.ForgeNotConfiguredError
	if !errors.As(err, &missing) || missing.Repository != "o/r" {
		t.Fatalf("lecture d'une PR : %v", err)
	}
	_, ok, err := f.Decode(application.Webhook{Delivery: "d-9", Signature: "x", Body: []byte("{}")})
	var invalid *application.InvalidWebhookError
	if ok || !errors.As(err, &invalid) || invalid.Delivery != "d-9" {
		t.Fatalf("webhook : ok %v, %v", ok, err)
	}
}
