package domain_test

import (
	"errors"
	"testing"

	"github.com/gplanchat/susan/internal/projects/domain"
)

func TestAnItemKeepsTheMilestoneItWasCreatedWith(t *testing.T) {
	s := spec()
	s.Milestone = 7
	item, err := domain.NewItem(s)
	if err != nil {
		t.Fatal(err)
	}
	if item.Milestone() != 7 {
		t.Fatalf("milestone %d, want 7", item.Milestone())
	}
}

func TestANegativeMilestoneIsRefused(t *testing.T) {
	s := spec()
	s.Milestone = -1
	_, err := domain.NewItem(s)
	var invalid *domain.InvalidItemError
	if !errors.As(err, &invalid) || invalid.Field != "milestone" {
		t.Fatalf("error %v, want InvalidItemError on milestone", err)
	}
}

func TestAMilestoneIsAttachedThenDetached(t *testing.T) {
	item, _ := domain.NewItem(spec())
	if err := item.AttachMilestone(3); err != nil {
		t.Fatal(err)
	}
	if item.Milestone() != 3 {
		t.Fatalf("milestone %d, want 3", item.Milestone())
	}
	if err := item.AttachMilestone(0); err != nil {
		t.Fatal(err)
	}
	if item.Milestone() != domain.NoMilestone {
		t.Fatalf("milestone %d, want none", item.Milestone())
	}
	var invalid *domain.InvalidItemError
	if err := item.AttachMilestone(-2); !errors.As(err, &invalid) || invalid.Field != "milestone" {
		t.Fatalf("error %v, want InvalidItemError on milestone", err)
	}
}

func TestThePriorityOfAnItemChanges(t *testing.T) {
	item, _ := domain.NewItem(spec())
	if err := item.SetPriority(domain.P0); err != nil {
		t.Fatal(err)
	}
	if item.Priority() != domain.P0 {
		t.Fatalf("priority %s, want P0", item.Priority())
	}
}

func TestAnUnknownPriorityLeavesThePriorityAsItWas(t *testing.T) {
	item, _ := domain.NewItem(spec())
	err := item.SetPriority("P9")
	var unknown *domain.UnknownPriorityError
	if !errors.As(err, &unknown) || unknown.Value != "P9" {
		t.Fatalf("error %v, want UnknownPriorityError P9", err)
	}
	if item.Priority() != domain.P2 {
		t.Fatalf("priority %s, want P2 kept", item.Priority())
	}
}

func TestPriorityParsing(t *testing.T) {
	for _, p := range []string{"P0", "P1", "P2", "P3"} {
		if got, ok := domain.ParsePriority(p); !ok || string(got) != p {
			t.Errorf("ParsePriority(%q) = %q, %v", p, got, ok)
		}
	}
	if _, ok := domain.ParsePriority("p1"); ok {
		t.Error("ParsePriority(p1) accepted a lower case priority")
	}
}
