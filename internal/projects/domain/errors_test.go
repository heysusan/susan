package domain_test

import (
	"errors"
	"testing"

	"github.com/gplanchat/susan/internal/projects/domain"
)

// The message of an error is constant: the context lives in typed fields (rule on errors, no interpolated data).
func TestTheMessageOfADomainErrorDoesNotDependOnItsFields(t *testing.T) {
	for name, pair := range map[string][2]error{
		"type":          {&domain.UnknownItemTypeError{Value: "a"}, &domain.UnknownItemTypeError{Value: "b"}},
		"priority":      {&domain.UnknownPriorityError{Value: "a"}, &domain.UnknownPriorityError{Value: "b"}},
		"item":          {&domain.InvalidItemError{Field: "a"}, &domain.InvalidItemError{Field: "b"}},
		"self link":     {&domain.SelfLinkError{ItemID: "a"}, &domain.SelfLinkError{ItemID: "b"}},
		"change":        {&domain.InvalidChangeError{Change: "a"}, &domain.InvalidChangeError{Change: "b"}},
		"no change":     {&domain.MissingChangeError{ItemID: "a"}, &domain.MissingChangeError{ItemID: "b"}},
		"backlog":       {&domain.NotInBacklogError{Status: domain.Ready}, &domain.NotInBacklogError{Status: domain.Done}},
		"human":         {&domain.HumanOnlyError{Kind: domain.Agent}, &domain.HumanOnlyError{Kind: domain.Human}},
		"kind":          {&domain.UnknownRequestKindError{Value: "a"}, &domain.UnknownRequestKindError{Value: "b"}},
		"request":       {&domain.InvalidRequestError{Field: "a"}, &domain.InvalidRequestError{Field: "b"}},
		"answered":      {&domain.AlreadyAnsweredError{RequestID: "a"}, &domain.AlreadyAnsweredError{RequestID: "b"}},
		"agent type":    {&domain.AgentTypeForbiddenError{Type: domain.Task}, &domain.AgentTypeForbiddenError{Type: domain.Epic}},
		"agent cap":     {&domain.AgentCapReachedError{Cap: 1}, &domain.AgentCapReachedError{Cap: 2}},
		"project set":   {&domain.ProjectAlreadySetError{Project: "a"}, &domain.ProjectAlreadySetError{Project: "b"}},
		"closed":        {&domain.ItemClosedError{ItemID: "a"}, &domain.ItemClosedError{ItemID: "b"}},
		"untyped":       {&domain.UntypedChangeNameError{Change: "a"}, &domain.UntypedChangeNameError{Change: "b"}},
		"review record": {&domain.InvalidReviewRecordError{Err: errors.New("a")}, &domain.InvalidReviewRecordError{Err: errors.New("b")}},
	} {
		if pair[0].Error() != pair[1].Error() || pair[0].Error() == "" {
			t.Errorf("%s : %q et %q", name, pair[0], pair[1])
		}
	}
}
