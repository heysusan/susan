package domain_test

import (
	"errors"
	"testing"

	"github.com/gplanchat/susan/internal/projects/domain"
)

var you = domain.Creator{Kind: domain.Human, Name: "gregory"}

func itemWithChange(t *testing.T, change string) *domain.Item {
	t.Helper()
	s := spec()
	s.Type, s.Parent, s.BlockedBy, s.Change = domain.Task, "", nil, change
	item, err := domain.NewItem(s)
	if err != nil {
		t.Fatal(err)
	}
	return item
}

func TestYouConfirmABacklogItemWhoseChangeIsValid(t *testing.T) {
	if err := domain.Confirm(itemWithChange(t, "add-auth"), domain.Backlog, you, true); err != nil {
		t.Fatal(err)
	}
}

func TestAnInvalidChangeRefusesTheConfirmation(t *testing.T) {
	err := domain.Confirm(itemWithChange(t, "add-auth"), domain.Backlog, you, false)

	var target *domain.InvalidChangeError
	if !errors.As(err, &target) || target.Change != "add-auth" {
		t.Fatalf("error: %v", err)
	}
}

func TestAnItemWithoutChangeCannotBeConfirmed(t *testing.T) {
	err := domain.Confirm(itemWithChange(t, ""), domain.Backlog, you, true)

	var target *domain.MissingChangeError
	if !errors.As(err, &target) {
		t.Fatalf("error: %v", err)
	}
}

func TestOnlyABacklogItemCanBeConfirmed(t *testing.T) {
	for _, s := range []domain.Status{domain.Ready, domain.InProgress, domain.AwaitingAnswer, domain.InReview, domain.Done} {
		err := domain.Confirm(itemWithChange(t, "add-auth"), s, you, true)

		var target *domain.NotInBacklogError
		if !errors.As(err, &target) || target.Status != s {
			t.Errorf("%s: %v", s, err)
		}
	}
}

func TestAnAgentCannotConfirm(t *testing.T) {
	agent := domain.Creator{Kind: domain.Agent, Name: "run-1"}

	err := domain.Confirm(itemWithChange(t, "add-auth"), domain.Backlog, agent, true)

	var target *domain.HumanOnlyError
	if !errors.As(err, &target) || target.Kind != domain.Agent {
		t.Fatalf("error: %v", err)
	}
}
