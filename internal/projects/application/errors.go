package application

import "github.com/gplanchat/susan/internal/projects/domain"

// Messages are stable; the context lives in typed fields. A cause, when there is one, is chained with Unwrap.

// InvalidWebhookError means a delivery of the forge failed the check of its signature. Delivery is its identifier.
type InvalidWebhookError struct{ Delivery string }

func (*InvalidWebhookError) Error() string {
	return "The webhook signature is invalid: the delivery is ignored."
}

// ItemNotFoundError means no item has this id.
type ItemNotFoundError struct{ ItemID domain.ItemID }

func (*ItemNotFoundError) Error() string { return "The item does not exist." }

// ChangeRepositoryNotFoundError is what a ChangeValidator that reads the forge returns when the repository is empty, or when
// the forge shows no Branch in it: there is nothing to validate the change against.
type ChangeRepositoryNotFoundError struct {
	Repository string
	Branch     string
}

func (*ChangeRepositoryNotFoundError) Error() string {
	return "The repository is not on the forge of the cluster, or lacks the branch the change is validated on."
}

// NoForgeRepositoryError means the change of the item cannot be validated: its project has no repository on the forge of
// the cluster, or the forge does not show it. The cause is chained.
type NoForgeRepositoryError struct {
	Item    domain.ItemID
	Project string
	Err     error
}

func (*NoForgeRepositoryError) Error() string {
	return "The project of the item has no repository on the forge of the cluster to validate its change in."
}
func (e *NoForgeRepositoryError) Unwrap() error { return e.Err }

// RequestNotFoundError means no request has this id.
type RequestNotFoundError struct{ RequestID domain.RequestID }

func (*RequestNotFoundError) Error() string { return "The request does not exist." }

// NoDelayError means the settings give no delay for this kind of request, so it has no deadline.
type NoDelayError struct{ Kind domain.RequestKind }

func (*NoDelayError) Error() string {
	return "No delay is set for this kind of request: set one in the settings of the project."
}

// StorageError means a port failed while a use case ran. Op names the use case; the cause is chained.
type StorageError struct {
	Op  string
	Err error
}

func (*StorageError) Error() string   { return "A port failed during the operation: see the cause." }
func (e *StorageError) Unwrap() error { return e.Err }

// ResumeFailedError means the answer is recorded but the run was not resumed. RequestID lets you retry the resumption.
type ResumeFailedError struct {
	RequestID domain.RequestID
	Err       error
}

func (*ResumeFailedError) Error() string {
	return "The answer is recorded but the run was not resumed: retry the resumption."
}
func (e *ResumeFailedError) Unwrap() error { return e.Err }

// NotAnsweredError means a resumption was asked for a request that has no answer yet.
type NotAnsweredError struct{ RequestID domain.RequestID }

func (*NotAnsweredError) Error() string { return "The request has no answer yet: answer it first." }

// StateNotReceivedError means a resumption was asked for a run whose state file has not reached the control plane: the
// agent sends it when awf stops, so a quick answer can come first. The request stays open; resume it again shortly.
type StateNotReceivedError struct{ Run domain.RunID }

func (*StateNotReceivedError) Error() string {
	return "The state file of the run has not arrived yet: resume the run again in a moment."
}

// StateNotFoundError means the control plane holds no state file for the run.
type StateNotFoundError struct{ Run domain.RunID }

func (*StateNotFoundError) Error() string {
	return "The control plane has no state file for this run."
}

// OperatorRefusal is an error of the operator client that carries what the operator said of its refusal: its code, and a
// title and a hint written for the person who starts the run. The title is empty when the operator gave no error document.
type OperatorRefusal interface {
	error
	Refusal() (code, title, hint string)
}

// StartFailedError means the operator did not start the run; the cause is chained.
type StartFailedError struct {
	Item domain.ItemID
	Err  error
}

func (*StartFailedError) Error() string   { return "The run could not be started: see the cause." }
func (e *StartFailedError) Unwrap() error { return e.Err }

// RunNotLinkedError means a run was started but could not be linked to its item, so it was cancelled: start it again.
type RunNotLinkedError struct {
	Item domain.ItemID
	Run  domain.RunID
	Err  error
}

func (*RunNotLinkedError) Error() string {
	return "The run was started but could not be linked to its item, and was cancelled: start it again."
}
func (e *RunNotLinkedError) Unwrap() error { return e.Err }

// ItemAmbiguousError means several items of the project match the change of a run order. Items are their ids, sorted. Err
// is set only when a started run was cancelled, with the failure of the cancellation.
type ItemAmbiguousError struct {
	Change string
	Items  []domain.ItemID
	Err    error
}

func (*ItemAmbiguousError) Error() string {
	return "Several items of the project match this change: name the item of the run."
}
func (e *ItemAmbiguousError) Unwrap() error { return e.Err }

// ItemMismatchError means the item named by a run order belongs to another project or another change than the order. Err
// is set only when a started run was cancelled, with the failure of the cancellation.
type ItemMismatchError struct {
	Item domain.ItemID
	Err  error
}

func (*ItemMismatchError) Error() string {
	return "The item belongs to another project or change than the run: name another item, or none."
}
func (e *ItemMismatchError) Unwrap() error { return e.Err }

// NotifyFailedError means the notifier could not send. The request itself is unaffected.
type NotifyFailedError struct {
	RequestID domain.RequestID
	Err       error
}

func (*NotifyFailedError) Error() string {
	return "The notification could not be sent: the request stays open."
}
func (e *NotifyFailedError) Unwrap() error { return e.Err }

// ForgeUnavailableError means the forge could not be read. The last known state stays and Freshness tells its age.
type ForgeUnavailableError struct {
	Repository string
	Err        error
}

func (*ForgeUnavailableError) Error() string {
	return "The forge could not be read: the last known state is kept."
}
func (e *ForgeUnavailableError) Unwrap() error { return e.Err }

// DefaultBranchMissingError means the repository has no default branch, or its head cannot be found.
type DefaultBranchMissingError struct{ Repository string }

func (*DefaultBranchMissingError) Error() string { return "The repository has no default branch." }

// ForgeNotConfiguredError means the dashboard runs without a forge: no pull request of Repository can be read.
type ForgeNotConfiguredError struct{ Repository string }

func (*ForgeNotConfiguredError) Error() string {
	return "No forge is configured: set FORGEJO_URL to follow pull requests."
}

// RunHasNoItemError means a request names no item and no item is attached to its run.
type RunHasNoItemError struct{ Run domain.RunID }

func (*RunHasNoItemError) Error() string {
	return "No item is attached to this run: name the item in the request."
}

// NotConfigured means a use case needs a port that the service was built without. Port names it.
type NotConfiguredError struct{ Port string }

func (*NotConfiguredError) Error() string {
	return "The service lacks a port that this operation needs."
}

// PublishFailedError means the real-time update did not reach the hub. The change it describes is recorded all the same.
type PublishFailedError struct{ Err error }

func (*PublishFailedError) Error() string   { return "The real-time update could not be published." }
func (e *PublishFailedError) Unwrap() error { return e.Err }

// RunNotFoundError means the operator does not list the run a person asked to cancel. Err is the answer of the operator.
type RunNotFoundError struct {
	Run domain.RunID
	Err error
}

func (*RunNotFoundError) Error() string   { return "The operator does not list the run." }
func (e *RunNotFoundError) Unwrap() error { return e.Err }

// RunFinishedError means the run ended before the operator received its cancellation. Err is the answer of the operator.
type RunFinishedError struct {
	Run domain.RunID
	Err error
}

func (*RunFinishedError) Error() string   { return "The run ended before the cancellation." }
func (e *RunFinishedError) Unwrap() error { return e.Err }

// OperatorUnreachableError means the operator did not answer the cancellation of the run. Err is the failed call or answer.
type OperatorUnreachableError struct {
	Run domain.RunID
	Err error
}

func (*OperatorUnreachableError) Error() string {
	return "The operator did not answer the cancellation."
}
func (e *OperatorUnreachableError) Unwrap() error { return e.Err }

// CostSourceError means the cost source failed while an estimate was computed; the cause is chained.
type CostSourceError struct{ Err error }

func (*CostSourceError) Error() string   { return "The costs of the past runs could not be read." }
func (e *CostSourceError) Unwrap() error { return e.Err }

// RunActiveError means the last run linked to the item is still active, so no second run was started.
type RunActiveError struct {
	Item domain.ItemID
	Run  domain.RunID
}

func (*RunActiveError) Error() string { return "A run of the item is still active." }

// NothingToMergeError means no branch of the item waits for a merge, or its branch is not on the forge, so no run was
// started.
type NothingToMergeError struct{ Item domain.ItemID }

func (*NothingToMergeError) Error() string {
	return "No branch of the item waits for a merge: no run was started."
}

// RunStateUnreadError means the state of the last run of the item could not be read, so no run was started. Err is the
// cause.
type RunStateUnreadError struct {
	Run domain.RunID
	Err error
}

func (*RunStateUnreadError) Error() string {
	return "The state of the last run of the item could not be read."
}
func (e *RunStateUnreadError) Unwrap() error { return e.Err }

// RepositoriesUnavailableError means the list of the repositories of the forge could not be read. The last list read stays.
type RepositoriesUnavailableError struct{ Err error }

func (*RepositoriesUnavailableError) Error() string {
	return "The repositories of the forge could not be read: the last list read is kept."
}
func (e *RepositoriesUnavailableError) Unwrap() error { return e.Err }

// InvalidCursorError means the cursor of a page is not one a previous page gave. Err is the decoding failure, when there is one.
type InvalidCursorError struct {
	Cursor string
	Err    error
}

func (*InvalidCursorError) Error() string {
	return "The cursor is not one a previous page gave: start again from the first page."
}
func (e *InvalidCursorError) Unwrap() error { return e.Err }

// MainMovedError means the default branch moved since the test: nothing is merged, and the answer is final.
type MainMovedError struct{ Err error }

func (*MainMovedError) Error() string {
	return "The default branch moved since the test: nothing is merged."
}
func (e *MainMovedError) Unwrap() error { return e.Err }

// BranchMovedError means the forge reports another head for the merge request: nothing is merged, and the answer is final.
type BranchMovedError struct{ Err error }

func (*BranchMovedError) Error() string {
	return "The branch moved since the test: nothing is merged."
}
func (e *BranchMovedError) Unwrap() error { return e.Err }

// MergeRefusedError means the merge was refused. Code is the code of the refusal, Status the HTTP status that goes with it
// (the status of the forge for forge_refused).
type MergeRefusedError struct {
	Code   string
	Status int
	Err    error
}

func (*MergeRefusedError) Error() string   { return "The merge was refused: nothing is merged." }
func (e *MergeRefusedError) Unwrap() error { return e.Err }

// MergePendingError means the head or the mergeability of the merge request Number of Project did not settle in time:
// nothing is merged, and the merge can be asked again.
type MergePendingError struct {
	Project string
	Number  int
	Err     error
}

func (*MergePendingError) Error() string {
	return "The merge request is still being checked: nothing is merged yet, ask again later."
}
func (e *MergePendingError) Unwrap() error { return e.Err }

// GateNotConfiguredError means the operator has no token of the gate account for a gated project: nothing is merged.
type GateNotConfiguredError struct{ Err error }

func (*GateNotConfiguredError) Error() string {
	return "The gate account is not configured in the operator: nothing is merged."
}
func (e *GateNotConfiguredError) Unwrap() error { return e.Err }

// ReviewNotFoundError means the item has no change, no project, or its change has no EGM review record.
type ReviewNotFoundError struct{ Item domain.ItemID }

func (*ReviewNotFoundError) Error() string { return "The change of the item has no EGM review record." }

// WaiverChangeMissingError means the item of a waiver names no change or no project.
type WaiverChangeMissingError struct{ Item domain.ItemID }

func (*WaiverChangeMissingError) Error() string { return "The item names no change or no project." }

// ReservedInputError means an input of a run order has a name that starts with nexus., which only the dashboard sets.
type ReservedInputError struct{ Input string }

func (*ReservedInputError) Error() string {
	return "An input name starts with nexus., which is reserved."
}

// ToolingChangedError means the branch changes the tooling paths of the factory, so no verification was started. Paths
// are the tooling paths it changes.
type ToolingChangedError struct{ Paths []string }

func (*ToolingChangedError) Error() string {
	return "The branch changes the tooling paths of the factory: no verification was started."
}

// NotAnAcceptorError means the author of a merge of a gated project is not one of its acceptors, so no run was started.
type NotAnAcceptorError struct{}

func (*NotAnAcceptorError) Error() string {
	return "The author is not an acceptor of the project: no run was started."
}

// AuthorMissingError means the merge request of a gated project carries no author, so no run was started.
type AuthorMissingError struct{}

func (*AuthorMissingError) Error() string {
	return "The request carries no author: sign in, then post the merge again."
}
