package kube

import "github.com/gplanchat/susan/internal/operator/domain"

// Messages are stable; the context lives in typed fields (never a value that could be sensitive).

// InvalidResourceError reports a WorkflowRun that cannot be read. Field names the unknown field when there is one.
type InvalidResourceError struct {
	Field string
	Err   error
}

func (*InvalidResourceError) Error() string {
	return "The WorkflowRun resource must be JSON with the known fields only; input values never go in it."
}
func (e *InvalidResourceError) Unwrap() error { return e.Err }

// InvalidInputNameError reports an input name a Secret cannot hold as a key. The values are never in it.
type InvalidInputNameError struct{ Name string }

func (*InvalidInputNameError) Error() string {
	return "An input name must have 1 to 253 characters among letters, digits, '-', '_' and '.', and cannot be '.' or '..'."
}

// VaultError wraps a failure of the Secret store; Op is put, get or delete and the cause is chained.
type VaultError struct {
	Op  string
	Err error
}

func (*VaultError) Error() string {
	return "The operator could not complete the operation on the Secret that holds the inputs of a run."
}
func (e *VaultError) Unwrap() error { return e.Err }

// SecretNotFoundError is what a SecretStore returns for a Secret that does not exist.
type SecretNotFoundError struct{}

func (*SecretNotFoundError) Error() string { return "The Secret does not exist." }

// RepositoryError wraps a failure of the cluster while it reads or writes runs; Op is find, open or save and the cause is chained.
type RepositoryError struct {
	Op  string
	Err error
}

func (*RepositoryError) Error() string {
	return "The operator could not read or write the WorkflowRun resources of the cluster."
}
func (e *RepositoryError) Unwrap() error { return e.Err }

// ExecutorError wraps a failure of the cluster while the executor creates or removes the workload of a run; Op is
// start, stop, discard, catch-up, journals or observe and the cause is chained.
type ExecutorError struct {
	Op  string
	Err error
}

func (*ExecutorError) Error() string {
	return "The operator could not create or remove the workload of a run in the cluster."
}
func (e *ExecutorError) Unwrap() error { return e.Err }

// UsageError wraps a failure of the cluster while the token consumption is stored or read; Op is append, all or between.
type UsageError struct {
	Op  string
	Err error
}

func (*UsageError) Error() string {
	return "The operator could not store or read the token consumption in the cluster."
}
func (e *UsageError) Unwrap() error { return e.Err }

// BudgetError wraps a failure of the cluster while a budget is stored or read; Op is get, save or all.
type BudgetError struct {
	Op  string
	Err error
}

func (*BudgetError) Error() string {
	return "The operator could not store or read a budget in the cluster."
}
func (e *BudgetError) Unwrap() error { return e.Err }

// CorruptBudgetError: the ConfigMap nexus-budget of Project no longer holds a budget the domain accepts.
type CorruptBudgetError struct {
	Project string
	Err     error
}

func (*CorruptBudgetError) Error() string {
	return "A budget kept in the cluster cannot be read back."
}
func (e *CorruptBudgetError) Unwrap() error { return e.Err }

// MissingRepositoryError: the run has a stack, which needs the repository to clone; the request did not carry it.
type MissingRepositoryError struct{ Run domain.RunID }

func (*MissingRepositoryError) Error() string {
	return "The run has a stack but no repository to clone."
}
