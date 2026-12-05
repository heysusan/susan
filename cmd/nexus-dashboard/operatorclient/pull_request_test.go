package operatorclient_test

import (
	"context"
	"errors"
	"testing"

	"github.com/gplanchat/susan/cmd/nexus-dashboard/operatorclient"
	"github.com/gplanchat/susan/internal/operator/application"
	projapp "github.com/gplanchat/susan/internal/projects/application"
)

// pulls opens pull requests as the test sets it, behind the real handler of the operator.
type pulls struct {
	repositories
	asked application.PullRequestRequest
	out   application.OpenedPullRequest
	err   error
}

func (p *pulls) OpenPullRequest(_ context.Context, req application.PullRequestRequest) (application.OpenedPullRequest, error) {
	p.asked = req
	return p.out, p.err
}

func TestThePullRequestOfABranchIsOpenedByTheOperator(t *testing.T) {
	op := &pulls{out: application.OpenedPullRequest{Number: 7, URL: "https://forge.example/acme/shop/pulls/7", Created: true}}
	c := preparationRig(t, op, true)
	req := operatorclient.PullRequestRequest{Repository: "acme/shop", Head: "feat/cart", Base: "trunk", Change: "feat-cart", Item: "item-1", Link: "https://board.example/board"}
	got, err := c.OpenPullRequest(context.Background(), req)
	if err != nil || got != (operatorclient.OpenedPullRequest{Number: 7, URL: "https://forge.example/acme/shop/pulls/7", Created: true}) {
		t.Fatalf("got %+v, %v", got, err)
	}
	want := application.PullRequestRequest{Repository: "acme/shop", Head: "feat/cart", Base: "trunk", Change: "feat-cart", Item: "item-1", Link: "https://board.example/board"}
	if op.asked != want {
		t.Fatalf("asked %+v", op.asked)
	}
}

func TestARefusedPullRequestCarriesTheRefusalOfTheOperator(t *testing.T) {
	c := preparationRig(t, &pulls{err: &application.NothingToMergeError{Repository: "acme/shop", Head: "feat/cart", Base: "trunk"}}, true)
	_, err := c.OpenPullRequest(context.Background(), operatorclient.PullRequestRequest{Repository: "acme/shop", Head: "feat/cart", Change: "feat-cart"})
	var refused projapp.OperatorRefusal
	if !errors.As(err, &refused) {
		t.Fatalf("error %v carries no refusal", err)
	}
	if code, title, _ := refused.Refusal(); code != "nothing_to_merge" || title == "" {
		t.Fatalf("refusal %q %q", code, title)
	}
}

func TestAnUnansweredPullRequestSaysSo(t *testing.T) {
	c := &operatorclient.Client{BaseURL: "http://127.0.0.1:1", Token: "operator-token"}
	_, err := c.OpenPullRequest(context.Background(), operatorclient.PullRequestRequest{Repository: "acme/shop", Head: "feat/cart", Change: "feat-cart"})
	var refused projapp.OperatorRefusal
	if !errors.As(err, &refused) {
		t.Fatalf("error %v carries no refusal", err)
	}
	if code, _, _ := refused.Refusal(); code != "pull_request_unanswered" {
		t.Fatalf("code %q", code)
	}
}
