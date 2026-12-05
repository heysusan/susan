package application_test

import (
	"errors"
	"testing"

	"github.com/gplanchat/susan/internal/projects/application"
)

func TestTheMessageOfAnApplicationErrorIsConstantAndItsCauseIsChained(t *testing.T) {
	cause := errors.New("cause")
	for name, pair := range map[string][2]error{
		"webhook":    {&application.InvalidWebhookError{Delivery: "a"}, &application.InvalidWebhookError{Delivery: "b"}},
		"item":       {&application.ItemNotFoundError{ItemID: "a"}, &application.ItemNotFoundError{ItemID: "b"}},
		"request":    {&application.RequestNotFoundError{RequestID: "a"}, &application.RequestNotFoundError{RequestID: "b"}},
		"delay":      {&application.NoDelayError{Kind: "a"}, &application.NoDelayError{Kind: "b"}},
		"unanswered": {&application.NotAnsweredError{RequestID: "a"}, &application.NotAnsweredError{RequestID: "b"}},
		"storage":    {&application.StorageError{Op: "a", Err: cause}, &application.StorageError{Op: "b", Err: cause}},
		"resume":     {&application.ResumeFailedError{RequestID: "a", Err: cause}, &application.ResumeFailedError{RequestID: "b", Err: cause}},
		"notify":     {&application.NotifyFailedError{RequestID: "a", Err: cause}, &application.NotifyFailedError{RequestID: "b", Err: cause}},
	} {
		if pair[0].Error() != pair[1].Error() || pair[0].Error() == "" {
			t.Errorf("%s : %q et %q", name, pair[0], pair[1])
		}
	}
	for name, err := range map[string]error{
		"storage": &application.StorageError{Err: cause}, "resume": &application.ResumeFailedError{Err: cause}, "notify": &application.NotifyFailedError{Err: cause},
	} {
		if !errors.Is(err, cause) {
			t.Errorf("%s : la cause n'est pas chaînée", name)
		}
	}
}
