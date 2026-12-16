package application

import "github.com/gplanchat/susan/internal/operator/domain"

// Messages are stable; the context lives in typed fields.

type UnknownProjectError struct{ Project domain.ProjectID }

func (*UnknownProjectError) Error() string { return "The project is not declared with the operator." }

type RunNotFoundError struct{ Run domain.RunID }

func (*RunNotFoundError) Error() string { return "No run has this identifier." }

// DependencyError wraps a failure of a port (storage, executor, vault, agent channel); the cause is chained.
type DependencyError struct {
	Port string
	Op   string
	Err  error
}

func (*DependencyError) Error() string {
	return "The operator could not complete the operation on one of its dependencies."
}
func (e *DependencyError) Unwrap() error { return e.Err }

// InputsNotFoundError tells that the vault holds no inputs for the run: they are gone for good. Any other error from
// the vault means it could not answer, and the run can try again.
type InputsNotFoundError struct {
	Run domain.RunID
	Err error
}

func (*InputsNotFoundError) Error() string   { return "The vault holds no inputs for this run." }
func (e *InputsNotFoundError) Unwrap() error { return e.Err }

// InvalidTokenKeyError reports a token key shorter than 32 bytes. The key is never in it.
type InvalidTokenKeyError struct{}

func (*InvalidTokenKeyError) Error() string { return "The token key must have at least 32 bytes." }

// InvalidInputError tells that the vault cannot keep an input: its name is refused. It is the author's to fix, and
// no outage. The value is never in it.
type InvalidInputError struct {
	Name string
	Err  error
}

func (*InvalidInputError) Error() string {
	return "An input name is refused: use letters, digits, '-', '_' and '.' only."
}
func (e *InvalidInputError) Unwrap() error { return e.Err }

// StateFileNotFoundError tells that no state file is kept for the run: there is nothing to resume from.
type StateFileNotFoundError struct {
	Run domain.RunID
	Err error
}

func (*StateFileNotFoundError) Error() string   { return "No state file is kept for this run." }
func (e *StateFileNotFoundError) Unwrap() error { return e.Err }

// PortUnsetError tells that the operator was built without a port that a message needs. The message stays
// unacknowledged, and its emitter sends it again.
type PortUnsetError struct{ Port string }

func (*PortUnsetError) Error() string {
	return "The operator has no destination for this kind of message."
}

// StackUnsupportedError tells that this operator cannot take a stack: it has no store or no converter for it.
type StackUnsupportedError struct{}

func (*StackUnsupportedError) Error() string { return "This operator does not run stacks." }

// CredentialsMissingError tells that the project lacks the Secret its runs with a stack read, or some of its keys. With
// credentials kept in files, Directory names the folder of the project and Secret is empty.
type CredentialsMissingError struct {
	Project   domain.ProjectID
	Secret    string
	Directory string
	Keys      []string // the missing keys
}

func (*CredentialsMissingError) Error() string {
	return "The project has no complete credentials Secret for its runs."
}

// ImageMissingError tells that the image the project declares for its agent (runtime.image) is not in the registry of the
// cluster: its pod could not start.
type ImageMissingError struct{ Image string }

func (*ImageMissingError) Error() string {
	return "The image of the agent is not in the registry of the cluster."
}

// ImageOutsideRegistryError tells that the image of the agent names another registry than the one of the cluster, whose
// address is Registry: the operator cannot check it, and the nodes pull from the cluster registry.
type ImageOutsideRegistryError struct{ Image, Registry string }

func (*ImageOutsideRegistryError) Error() string {
	return "The image of the agent is not in the registry of the cluster."
}

// StackConversionError tells that the files of the stack cannot be loaded; the cause, from the converter, says where.
type StackConversionError struct{ Err error }

func (*StackConversionError) Error() string   { return "The files of the stack cannot be converted." }
func (e *StackConversionError) Unwrap() error { return e.Err }

// StackRefusedError tells that the stack holds services the run is refused for. Warnings lists them, each naming its service.
type StackRefusedError struct{ Warnings []domain.Warning }

func (*StackRefusedError) Error() string { return "The stack holds services the run is refused for." }

// StackNotFoundError tells that no stack is kept for the run: it has none, or it is over.
type StackNotFoundError struct {
	Run domain.RunID
	Err error
}

func (*StackNotFoundError) Error() string   { return "No stack is kept for this run." }
func (e *StackNotFoundError) Unwrap() error { return e.Err }

// ForeignNamespaceError means the namespace a project would take exists and is not marked as a project of nexus.
type ForeignNamespaceError struct{ Namespace string }

func (*ForeignNamespaceError) Error() string {
	return "The namespace exists and is not a project of nexus: choose another name."
}

// ModelKeyMissingError means the credentials Secret of a project has no key of the model, the request gives none, and the
// cluster has none to copy.
type ModelKeyMissingError struct{}

func (*ModelKeyMissingError) Error() string {
	return "The credential of the model is missing: set the key of the cluster once (nexusadm model-key set), or give the project " +
		"a key of its own (nexusadm project create --api-key or --oauth-token), then run the preparation again."
}

// ModelCredentialInvalidError means a credential of the model of the cluster is empty or holds a blank character. The value is
// never in it.
type ModelCredentialInvalidError struct{}

func (*ModelCredentialInvalidError) Error() string {
	return "The credential of the model is empty or holds a blank character."
}

// ModelCredentialsConflictError means a request gives both the key of the model and the OAuth token of Claude Code.
type ModelCredentialsConflictError struct{}

func (*ModelCredentialsConflictError) Error() string {
	return "Give either the key of the model or the OAuth token of Claude Code, not both."
}

// ForgeCall names a call of the operator to the forge, in the preparation of a project or the rotation of its token.
type ForgeCall string

const (
	ForgeCallAccount      ForgeCall = "account"      // read or create the service account of the project
	ForgeCallCollaborator ForgeCall = "collaborator" // make the account a collaborator of the repository
	ForgeCallToken        ForgeCall = "token"        // issue the token of the account and drop the former ones
	ForgeCallRepository   ForgeCall = "repository"   // read the repository a project is prepared for
	ForgeCallContents     ForgeCall = "contents"     // read a file of a repository to prepare
	ForgeCallCommit       ForgeCall = "commit"       // commit the preparation of a repository
	ForgeCallUser         ForgeCall = "user"         // read the account of the operator, committer of a preparation
	ForgeCallBranch       ForgeCall = "branch"       // read the head branch of a pull request
	ForgeCallCompare      ForgeCall = "compare"      // compare the head branch of a pull request with its base
	ForgeCallProtection   ForgeCall = "protection"   // read, create or update the protection of a branch
	ForgeCallPull         ForgeCall = "pull"         // list or open the pull requests of a repository
)

// ForgeStatusError means the forge answered a call with a status other than the expected ones. Call and Status name the
// call and the answer; the token is never in it.
type ForgeStatusError struct {
	Call   ForgeCall
	Status int
}

func (*ForgeStatusError) Error() string {
	return "The forge answered a call of the operator with an unexpected status."
}

// RepositoryConflictError means a preparation names a repository other than the one recorded for the project. Nothing is
// written.
type RepositoryConflictError struct {
	Project   string
	Recorded  string
	Requested string
}

func (*RepositoryConflictError) Error() string {
	return "The project already has a recorded repository, other than the one of the request."
}

// ModelCredentialStoreMissingError means the Secret that keeps the credential of the model of the cluster does not exist:
// the chart creates it, and the operator may not. Namespace and Secret name it; the cause is chained.
type ModelCredentialStoreMissingError struct {
	Namespace, Secret string
	Err               error
}

func (*ModelCredentialStoreMissingError) Error() string {
	return "The Secret that keeps the credential of the model of the cluster does not exist: upgrade the chart, which creates it."
}
func (e *ModelCredentialStoreMissingError) Unwrap() error { return e.Err }

// RepositoryUnknownError means the forge of the cluster holds no repository of this name. Nothing is recorded.
type RepositoryUnknownError struct{ Repository string }

func (*RepositoryUnknownError) Error() string {
	return "The forge of the cluster holds no repository of this name."
}

// RepositoryExternalError means a repository of an external forge was given where only one of the forge of the cluster
// becomes a project on demand. Nothing is recorded.
type RepositoryExternalError struct{ Repository string }

func (*RepositoryExternalError) Error() string {
	return "Only a repository of the forge of the cluster becomes a project on demand."
}

// ProjectIDExhaustedError means every attributed id drawn for a new project was already taken. Nothing is recorded.
type ProjectIDExhaustedError struct{ Attempts int }

func (*ProjectIDExhaustedError) Error() string {
	return "Every project id drawn for the repository was already taken."
}

// BudgetExhaustedError tells that the spend of the month of the project has reached a cap. Kind names the cap, the euro
// cap when both are; Spent and Cap are tokens, or micros of a euro for the euro cap.
type BudgetExhaustedError struct {
	Project domain.ProjectID
	Kind    domain.CapKind
	Spent   uint64
	Cap     uint64
}

func (*BudgetExhaustedError) Error() string {
	return "The project has reached its monthly budget: raise or unset the cap on its Budget page."
}

// BudgetUnreadableError tells that the spend of the month of a capped project cannot be read. Unpriced is the number of
// tokens of a model without a price under a euro cap; Err is the cause of a failed read.
type BudgetUnreadableError struct {
	Project  domain.ProjectID
	Unpriced uint64
	Err      error
}

func (*BudgetUnreadableError) Error() string {
	return "The spend of the project cannot be read, so its budget cannot be checked."
}
func (e *BudgetUnreadableError) Unwrap() error { return e.Err }

// GateTokenMissingError tells that the token file of the gate account is missing or empty; Err is the read error.
type GateTokenMissingError struct {
	Path string
	Err  error
}

func (*GateTokenMissingError) Error() string {
	return "The token file of the gate account is missing or empty."
}
func (e *GateTokenMissingError) Unwrap() error { return e.Err }

// GateNotConfiguredError tells that the gate account is not configured for a gated project; the cause is chained.
type GateNotConfiguredError struct{ Err error }

func (*GateNotConfiguredError) Error() string   { return "The gate account is not configured." }
func (e *GateNotConfiguredError) Unwrap() error { return e.Err }

// DefaultBranchMissingError means the forge gives no default branch for the repository: it does not hold it, or the
// repository is empty. The gate cannot protect a branch it cannot name.
type DefaultBranchMissingError struct{ Repository string }

func (*DefaultBranchMissingError) Error() string { return "The repository has no default branch." }

// GateSetupError means the gate account could not be set on the repository of a gated project; the cause is chained.
type GateSetupError struct {
	Project domain.ProjectID
	Err     error
}

func (*GateSetupError) Error() string {
	return "The gate could not be set on the repository of the project."
}
func (e *GateSetupError) Unwrap() error { return e.Err }
