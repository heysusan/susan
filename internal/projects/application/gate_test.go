package application_test

import (
	"context"
	"errors"
	"testing"

	"github.com/gplanchat/susan/internal/projects/application"
)

// Spec dashboard-api « Gate of an item » (design D6): without the store of the gate events, the gate of an item reads
// nothing and names the missing port.
func TestGateViewNotConfigured(t *testing.T) {
	t.Run("a nil GateEvents gives a NotConfiguredError", func(t *testing.T) {
		r := newMergeRig(t, evidenceInProgress, progressWith(12, 12, application.PlaceMain, application.PlaceNone))
		r.e.svc.GateEvents = nil

		_, err := r.e.svc.Gate(context.Background(), "s1")

		missing, ok := errors.AsType[*application.NotConfiguredError](err)
		if !ok || missing.Port != "GateEvents" {
			t.Errorf("error %v, want a NotConfiguredError for GateEvents", err)
		}
	})
}
