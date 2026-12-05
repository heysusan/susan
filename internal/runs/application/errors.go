package application

import "github.com/gplanchat/susan/internal/runs/domain"

// Messages are stable; the context lives in typed fields and the cause is chained.

type SourceUnavailableError struct{ Cause error }

func (*SourceUnavailableError) Error() string   { return "The workflow source could not be read." }
func (e *SourceUnavailableError) Unwrap() error { return e.Cause }

type RunSyncError struct {
	RunID domain.RunID
	Cause error
}

func (*RunSyncError) Error() string   { return "A run could not be brought up to date." }
func (e *RunSyncError) Unwrap() error { return e.Cause }

type PublishError struct{ Cause error }

func (*PublishError) Error() string   { return "The run events could not be published." }
func (e *PublishError) Unwrap() error { return e.Cause }

type RunNotFoundError struct{ RunID domain.RunID }

func (*RunNotFoundError) Error() string { return "No run has this identifier." }
