package application

import (
	"context"

	"github.com/gplanchat/susan/internal/projects/domain"
)

// CancelRun asks the operator to cancel a run for a person. It returns *RunNotFoundError, *RunFinishedError or
// *OperatorUnreachableError from the canceller, and *NotConfiguredError without one.
func (s *Service) CancelRun(ctx context.Context, run domain.RunID) error {
	if s.Canceller == nil {
		return &NotConfiguredError{Port: "Canceller"}
	}
	return s.Canceller.CancelRun(ctx, run)
}
