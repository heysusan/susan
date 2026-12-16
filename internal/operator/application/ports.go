// Package application holds the operator's use cases: request, schedule, cancel, follow the agent, detect a lost run.
package application

import (
	"context"
	"slices"
	"time"

	"github.com/gplanchat/susan/internal/operator/domain"
)

// RunRepository holds the runs. Open returns the runs that are not terminal (queued, starting, running); All returns
// every run; OfProject returns every run of one project.
type RunRepository interface {
	Find(ctx context.Context, id domain.RunID) (*domain.Run, bool, error)
	Save(ctx context.Context, run *domain.Run) error
	Open(ctx context.Context) ([]*domain.Run, error)
	All(ctx context.Context) ([]*domain.Run, error)
	OfProject(ctx context.Context, project domain.ProjectID) ([]*domain.Run, error)
}

// Rejection is a stored run that the repository leaves out because it contradicts the run model. Field names the
// field at fault; no value ever goes in it.
type Rejection struct {
	Project domain.ProjectID
	Run     domain.RunID
	Field   string
}

// Rejections lists the resources the repository left out and marks each one failed, with the reason, so that its
// author sees it. A marked resource is no longer listed.
type Rejections interface {
	Pending(ctx context.Context) ([]Rejection, error)
	Fail(ctx context.Context, r Rejection, at time.Time) error
}

// Projects tells which projects the operator serves.
type Projects interface {
	Known(ctx context.Context, project domain.ProjectID) (bool, error)
}

// StartSpec is what the executor needs to create the workload of a run.
type StartSpec struct {
	Run      domain.RunID
	Project  domain.ProjectID
	Workflow string
	Inputs   domain.Inputs
	Resume   *domain.Resume // set for a run that resumes a suspended one
	// Environment holds the services of the stack of the project, to run next to the agent; nil for a run without a stack.
	Environment *domain.Environment
	// Repository is cloned into the pod of a run that has an Environment.
	Repository *domain.Repository
	// Image is the image of the agent the project declares; empty: the base image of the executor.
	Image string
}

// Reserver tells what the workload of a run reserves on the cluster. Absent when the engine reserves nothing (Docker).
type Reserver interface {
	Reservation(spec StartSpec) (domain.Reservation, error)
}

// Executor creates and removes the workload (Job, PipelineRun...) that runs nexus-collector. Discard removes what the
// workload keeps after its end to deliver late messages (the journal volume): a run that kept nothing is not an error.
type Executor interface {
	Start(ctx context.Context, spec StartSpec) error
	Stop(ctx context.Context, id domain.RunID) error
	// CatchUp starts the workload that delivers the journal of a run whose own workload is over. It bounds its own
	// duration. Starting it twice is not an error.
	CatchUp(ctx context.Context, project domain.ProjectID, id domain.RunID) error
	Discard(ctx context.Context, project domain.ProjectID, id domain.RunID) error
	// Journals lists what the workloads still keep, in every project, for the clean-up of what no run claims any more.
	Journals(ctx context.Context) ([]Journal, error)
}

// Journal is what the workload of a run keeps after its end, and since when.
type Journal struct {
	Project   domain.ProjectID
	Run       domain.RunID
	CreatedAt time.Time
}

// InputVault keeps the input values of a run from its request until it ends, outside the run itself. The project
// addresses the vault: the workload reads the values in the project's own namespace. Get returns an
// *InputsNotFoundError when the vault holds nothing for the run, and any other error when it cannot answer.
type InputVault interface {
	Put(ctx context.Context, project domain.ProjectID, id domain.RunID, inputs domain.Inputs) error
	Get(ctx context.Context, project domain.ProjectID, id domain.RunID) (domain.Inputs, error)
	Delete(ctx context.Context, project domain.ProjectID, id domain.RunID) error
}

// StackRecord is what the operator keeps of the stack of a run from its request until it ends: the environment it converted
// at the request, with its warnings, and the repository the run clones.
type StackRecord struct {
	Repository  domain.Repository
	Environment domain.Environment
	Image       string // the image of the agent; empty: the base image
}

// Images tells whether an image is in the registry of the cluster, where the nodes pull it. A reference to another registry
// gives an *ImageOutsideRegistryError: it cannot be checked.
type Images interface {
	Exists(ctx context.Context, ref string) (bool, error)
}

// StackVault keeps the StackRecord of a run, in the namespace of its project. The files of a stack may hold sensitive
// values (the interpolation of a password), so the record lives in a Secret and never in the resource of the run. Get returns
// a *StackNotFoundError when the run has none.
type StackVault interface {
	Put(ctx context.Context, project domain.ProjectID, id domain.RunID, record StackRecord) error
	Get(ctx context.Context, project domain.ProjectID, id domain.RunID) (StackRecord, error)
	Delete(ctx context.Context, project domain.ProjectID, id domain.RunID) error
}

// Credentials tells which keys of the credentials Secret of a project are missing: all of them when the Secret does not
// exist, none when it is complete. It never reads a value out.
type Credentials interface {
	Missing(ctx context.Context, project domain.ProjectID) ([]string, error)
}

// ForgeTokens reads the forge token of a project, the key forge-token of its credentials. A missing or empty key gives
// ForgeTokenMissingError. The token is never logged or returned to a caller of the API.
type ForgeTokens interface {
	Token(ctx context.Context, project domain.ProjectID) (string, error)
}

// ForgeTokenMissingError tells that the credentials of the project hold no forge token; Err is the cause, if any.
type ForgeTokenMissingError struct {
	Project domain.ProjectID
	Err     error
}

func (*ForgeTokenMissingError) Error() string {
	return "The credentials of the project hold no forge token."
}

func (e *ForgeTokenMissingError) Unwrap() error { return e.Err }

// CredentialKeys are the keys of the credentials of a project, and the only ones: the credential of the model for the agent
// (ModelKeys, one of the two), the forge account for the clone and the push.
var CredentialKeys = []string{"anthropic-api-key", "claude-code-oauth-token", "forge-user", "forge-token"}

// ModelKeys are the two credentials of the model: a key of the API (ANTHROPIC_API_KEY) or an OAuth token of Claude Code
// (CLAUDE_CODE_OAUTH_TOKEN, from claude setup-token). A project needs one of them.
var ModelKeys = []string{"anthropic-api-key", "claude-code-oauth-token"}

// RequiredMissing keeps, of the keys a project lacks, those that stop a run: the forge account, and the credential of the
// model, named anthropic-api-key, only when the project holds neither of the ModelKeys.
func RequiredMissing(missing []string) []string {
	lacksModel := slices.Contains(missing, ModelKeys[0]) && slices.Contains(missing, ModelKeys[1])
	var out []string
	for _, k := range missing {
		switch {
		case k == ModelKeys[1]:
		case k == ModelKeys[0] && !lacksModel:
		default:
			out = append(out, k)
		}
	}
	return out
}

// CredentialsDirectory is what Credentials that live in files also tell: the folder of a project, which the error names
// in place of a Secret.
type CredentialsDirectory interface {
	Directory(project domain.ProjectID) string
}

// StackConverter turns the files of a stack into an environment. A file that Compose cannot load is an error; a feature the
// pod does not carry is a warning of the environment.
type StackConverter interface {
	Convert(ctx context.Context, stack domain.Stack) (domain.Environment, error)
}

// WorkloadPhase is what the cluster says about the workload of a run.
type WorkloadPhase string

const (
	WorkloadActive WorkloadPhase = "active" // the pod exists and has not ended
	// WorkloadStarting: the workload still prepares the run (clone, services of the stack) and nexus-agent has not started,
	// so no heartbeat is due yet. The engine bounds this phase.
	WorkloadStarting  WorkloadPhase = "starting"
	WorkloadSucceeded WorkloadPhase = "succeeded" // the agent exited with 0
	WorkloadFailed    WorkloadPhase = "failed"    // the agent exited with ExitCode
	WorkloadGone      WorkloadPhase = "gone"      // no workload, or none that tells how the run ended
)

// Workload is the state of the workload of a run, read from the cluster and not from the agent.
type Workload struct {
	Phase    WorkloadPhase
	ExitCode int
	CatchUp  WorkloadPhase // active, succeeded or failed; empty when the run has no catch-up
	// Cause is set when the workload failed before awf ran (the clone of the repository): the journal holds nothing, and
	// the run fails with this cause.
	Cause *domain.Cause
	// Push is the report of the push container of a merge-change run, read once the workload has ended; nil when the
	// workload is active or the container left no report.
	Push *domain.Push
	// Since is when the agent of an active workload started, zero when the engine does not say. The silence of the run
	// counts from it at the earliest: the agent sends no heartbeat before it starts.
	Since time.Time
}

// Workloads tells what became of the workload of a run, for the run whose agent no longer speaks.
type Workloads interface {
	Observe(ctx context.Context, project domain.ProjectID, id domain.RunID) (Workload, error)
}

// AgentChannel sends a cancellation to the agent of a run.
type AgentChannel interface {
	Cancel(ctx context.Context, id domain.RunID) error
}

// IDs creates run identifiers.
type IDs interface{ New() domain.RunID }

// UsageRepository keeps the token consumption of the runs. Append is idempotent on (run, seq): a resend after a
// reconnection, or a retry after a failed save of the run, does not count twice. Between returns the consumptions of
// the listed runs of the project with from <= At < to; an empty list of runs gives nil.
type UsageRepository interface {
	Append(ctx context.Context, c domain.Consumption) error
	All(ctx context.Context) ([]domain.Consumption, error)
	Between(ctx context.Context, project domain.ProjectID, runs []domain.RunID, from, to time.Time) ([]domain.Consumption, error)
}

// Requests hands a question of a run to the control plane of the requests, which shows it to a person. Deposit must be
// idempotent on (run, question): an emitter sends a request again until it is acknowledged.
type Requests interface {
	Deposit(ctx context.Context, project domain.ProjectID, id domain.RunID, req Request) error
}

// StateFiles keeps the AWF state file of a suspended run, and gives it back to the run that resumes it. Get returns a
// *StateFileNotFoundError when nothing is kept for the run.
type StateFiles interface {
	Put(ctx context.Context, project domain.ProjectID, id domain.RunID, file StateFile) error
	Get(ctx context.Context, project domain.ProjectID, id domain.RunID) ([]byte, error)
}

// Reports hands to the control plane of the requests the tokens that a workflow reports for a step. Report must succeed
// before the report is acknowledged, and must be idempotent on (run, step).
//
// The step changes of a run need no such port: the control plane of the requests follows the flow of events that the
// operator serves, and catches up from it after an outage.
type Reports interface {
	Report(ctx context.Context, project domain.ProjectID, id domain.RunID, report UsageReport) error
}

// Spending gives the spend of a project in a month, counted up to now.
type Spending interface {
	MonthSpend(ctx context.Context, project domain.ProjectID, month domain.Month, now time.Time) (domain.Spend, error)
}

// BudgetStore keeps the budget of each project. Get returns an empty budget for a project without one.
type BudgetStore interface {
	Get(ctx context.Context, project domain.ProjectID) (*domain.Budget, error)
	Save(ctx context.Context, b *domain.Budget) error
	All(ctx context.Context) ([]*domain.Budget, error)
}
