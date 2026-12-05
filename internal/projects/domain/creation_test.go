package domain_test

import (
	"errors"
	"testing"

	"github.com/gplanchat/susan/internal/projects/domain"
)

var agentCreator = domain.Creator{Kind: domain.Agent, Name: "run-1"}

func TestAnAgentCreatesABugOrASpikeBelowTheCap(t *testing.T) {
	for _, typ := range []domain.ItemType{domain.Bug, domain.Spike} {
		if err := domain.AuthorizeCreation(typ, agentCreator, 2, 3); err != nil {
			t.Errorf("%s : %v", typ, err)
		}
	}
}

func TestAnAgentCannotCreateAnotherType(t *testing.T) {
	for _, typ := range []domain.ItemType{domain.Epic, domain.Task, domain.SubTask} {
		err := domain.AuthorizeCreation(typ, agentCreator, 0, 3)

		var target *domain.AgentTypeForbiddenError
		if !errors.As(err, &target) || target.Type != typ {
			t.Errorf("%s : %v", typ, err)
		}
	}
}

func TestAnAgentIsRefusedOnceTheCapIsReachedAndTheErrorNamesIt(t *testing.T) {
	for _, created := range []int{3, 4} {
		err := domain.AuthorizeCreation(domain.Bug, agentCreator, created, 3)

		var target *domain.AgentCapReachedError
		if !errors.As(err, &target) || target.Cap != 3 {
			t.Errorf("%d créés : %v", created, err)
		}
	}
}

func TestACapOfZeroForbidsAgentCreation(t *testing.T) {
	var target *domain.AgentCapReachedError
	if err := domain.AuthorizeCreation(domain.Spike, agentCreator, 0, 0); !errors.As(err, &target) {
		t.Fatalf("erreur : %v", err)
	}
}

func TestAPersonCreatesAnyTypeWhateverTheCap(t *testing.T) {
	for _, typ := range []domain.ItemType{domain.Epic, domain.Task, domain.SubTask, domain.Bug, domain.Spike} {
		if err := domain.AuthorizeCreation(typ, you, 99, 3); err != nil {
			t.Errorf("%s : %v", typ, err)
		}
	}
}
