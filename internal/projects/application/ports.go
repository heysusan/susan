package application

import (
	"context"
	"time"

	"github.com/gplanchat/susan/internal/projects/domain"
)

// ItemRepository is the driven port holding the items.
type ItemRepository interface {
	Find(ctx context.Context, id domain.ItemID) (*domain.Item, bool, error)
	Save(ctx context.Context, item *domain.Item) error
	All(ctx context.Context) ([]*domain.Item, error)
	// ByParent lists the children of an item, for the status of an Epic.
	ByParent(ctx context.Context, parent domain.ItemID) ([]*domain.Item, error)
}

// RequestRepository is the driven port holding the requests.
type RequestRepository interface {
	Find(ctx context.Context, id domain.RequestID) (*domain.Request, bool, error)
	// FindByQuestion returns the request that a run opened with this question id, to deduplicate two deposits.
	FindByQuestion(ctx context.Context, run domain.RunID, questionID string) (*domain.Request, bool, error)
	Open(ctx context.Context) ([]*domain.Request, error)
	ByItem(ctx context.Context, item domain.ItemID) ([]*domain.Request, error)
	// ByRun lists the requests of a run in the order they were asked.
	ByRun(ctx context.Context, run domain.RunID) ([]*domain.Request, error)
	// Deposit records a new request and the state file of its run in one transaction: either both exist or neither does.
	Deposit(ctx context.Context, request *domain.Request, state []byte) error
	// Save records the change of an existing request, such as its answer.
	Save(ctx context.Context, request *domain.Request) error
}

// StateStore is the driven port that returns the state file kept at the suspension of a run, byte for byte. The file is
// written by RequestRepository.Deposit; it stays while the request is open.
type StateStore interface {
	State(ctx context.Context, run domain.RunID) ([]byte, bool, error)
	// Put stores the state file of a run, replacing the previous one, and cancels any scheduled removal: nexus-collector sends the
	// file when awf stops, and a run that stops again after a resumption is suspended again.
	Put(ctx context.Context, run domain.RunID, data []byte) error
	// Expire schedules the removal of the file at the given time: 7 days after the resumed run ends.
	Expire(ctx context.Context, run domain.RunID, at time.Time) error
}

// Notification is what the notifier sends for a request: a link to answer it.
type Notification struct {
	RequestID domain.RequestID
	Kind      domain.RequestKind
	Question  string
	Link      string
	Overdue   bool // the deadline passed and the request needs you: an alert, not a first notice
}

// Notifier is the driven port that tells you a request waits for an answer. A failure never blocks the request.
type Notifier interface {
	Notify(ctx context.Context, n Notification) error
}

// ChangeProgressReader is the driven port that reads the progress of a change of a project on the forge. Retain drops what the
// reader keeps for every change outside keep.
type ChangeProgressReader interface {
	Progress(ctx context.Context, project, change string) (ChangeProgress, error)
	Retain(keep []ChangeRef)
}

// WaiverRepository holds the waivers granted on the dashboard. OfChange returns those of a change of a project, newest
// first.
type WaiverRepository interface {
	Add(ctx context.Context, w domain.Waiver) error
	OfChange(ctx context.Context, project, change string) ([]domain.Waiver, error)
}

// ReviewRecordReader reads the EGM review record of a change of a project; found is false when the change has none.
type ReviewRecordReader interface {
	ReviewRecord(ctx context.Context, project, change string) (record domain.ReviewRecord, found bool, err error)
}

// CIState is the result of the checks of a pull request.
type CIState string

const (
	CIUnknown CIState = "" // the source did not say, as a pull request webhook does not carry the checks
	CIPending CIState = "pending"
	CIPassed  CIState = "passed"
	CIFailed  CIState = "failed"
)

// PullRequest is the state of a pull request, as the forge reports it.
type PullRequest struct {
	Repository string
	Number     int
	Branch     string // head branch, which links the pull request to an item
	Open       bool
	Merged     bool
	CI         CIState
}

// Webhook is a delivery from the forge, as received: the adapter checks its signature and decodes it.
type Webhook struct {
	Event     string
	Delivery  string
	Signature string
	Body      []byte
}

// WebhookNotice is what an authentic delivery reports. PullRequest is set when the delivery carries the pull request itself
// (opened, merged, closed). It is nil when the delivery only says that something changed in Repository, as a CI result
// does: the caller then reads the open pull requests again.
type WebhookNotice struct {
	Repository  string
	PullRequest *PullRequest
}

// Forge is the driven port to the code forge, read only: it opens, comments and merges nothing.
type Forge interface {
	PullRequest(ctx context.Context, repository string, number int) (PullRequest, error)
	// OpenPullRequests lists the open ones, for the catch-up at startup and at interval.
	OpenPullRequests(ctx context.Context, repository string) ([]PullRequest, error)
	// Decode checks the authenticity of a delivery and says what it reports. It returns an InvalidWebhookError for a bad
	// signature and ok false for an event the control plane ignores.
	Decode(w Webhook) (n WebhookNotice, ok bool, err error)
}

// BranchHeads is the default branch of a repository and the head commit of each of its branches, by name.
type BranchHeads struct {
	Default string
	Heads   map[string]string
}

// BranchReader is the optional part of the Forge port that reads the branches of a repository: ForgeSync uses it when the
// forge implements it, to tell a build branch merged without a pull request.
type BranchReader interface {
	Branches(ctx context.Context, repository string) (BranchHeads, error)
	// Ahead counts the commits of head that base does not hold.
	Ahead(ctx context.Context, repository, base, head string) (int, error)
}

// ResumeOrder asks for the resumption of a suspended run: restore its state file, then `awf resume <Run> --from <Step>`
// with the answer as the input named in Inputs (reponse_1, reponse_2...). Inputs persist across resumptions, so only the new
// answer travels.
type ResumeOrder struct {
	Run    domain.RunID
	Step   string
	Inputs map[string]string
}

// Resumer is the driven port that resumes a suspended run, in a new Job.
type Resumer interface {
	Resume(ctx context.Context, order ResumeOrder) error
}

// FactSource is the driven port for what the status of an item depends on besides its requests, its tasks and its blockers:
// your confirmation, the runs of the item, its pull request and the closure of a Spike. It fills Confirmed, Started,
// PROpen, PRMerged and Closed of the evidence and leaves the rest to the service.
type FactSource interface {
	Facts(ctx context.Context, item *domain.Item) (domain.Evidence, error)
}

// ChangeValidator is the driven port that validates the change of an item (`openspec validate <change> --strict`).
// repository is the repository of the item on the forge of the cluster, "owner/name", or empty when the item has none. It
// returns false, without error, for a change that exists and is invalid or that does not exist. A
// *ChangeRepositoryNotFoundError means the validator reads the forge and the repository is empty or not there; any other
// error means the validation itself could not run.
type ChangeValidator interface {
	Valid(ctx context.Context, repository, change string) (bool, error)
}

// Confirmations is the driven port that keeps the one status change that a person makes: backlog to ready.
type Confirmations interface {
	Confirmed(ctx context.Context, id domain.ItemID) (bool, error)
	Record(ctx context.Context, id domain.ItemID, by domain.Creator, at time.Time) error
}

// IDs makes the identifiers of new items.
type IDs interface{ New() string }

// RunLinks is the driven port that records that a run works on an item and keeps which item each run works on and which runs resume one another. A question belongs
// to the root run, the first of a chain: the run that resumes it is a new run of the operator, and the answers, the state file
// and the numbering of the questions stay with the root.
type RunLinks interface {
	RunItems
	// Link records a run of an item. root is the first run of its chain; a run that resumes no other is its own root. Linking
	// a run again changes nothing.
	Link(ctx context.Context, run domain.RunID, item domain.ItemID, root domain.RunID, kind domain.RunKind) error
	// Root returns the root of the chain a run belongs to. found is false for a run nobody linked.
	Root(ctx context.Context, run domain.RunID) (root domain.RunID, found bool, err error)
	// Latest returns the last run linked to a root: the one that stopped on the question to resume.
	Latest(ctx context.Context, root domain.RunID) (run domain.RunID, found bool, err error)
	// LinksOf lists the links of an item in the order they were linked.
	LinksOf(ctx context.Context, item domain.ItemID) ([]RunLink, error)
	// Classify writes kind on the link of run only when that link has an empty kind. A run nobody linked changes nothing
	// and returns nil.
	Classify(ctx context.Context, run domain.RunID, kind domain.RunKind) error
}

// MergeRecord is the merge kept on the link of a merge run: the branch and head it checks, then its outcome.
type MergeRecord struct {
	Run         domain.RunID
	Item        domain.ItemID
	Branch      string
	Head        string
	Outcome     domain.MergeOutcome
	PullRequest int
	Commit      string
	ForgeStatus int
	Base        string
	Image       string
	Attempt     int
}

// GateEvents is the driven port that keeps the gate events that go with no merge record (verification_refused). Append
// sets Version to the last version of the stream plus one; Stream reads the events of a stream in version order.
type GateEvents interface {
	Append(ctx context.Context, e domain.GateEvent) error
	Stream(ctx context.Context, stream string) ([]domain.GateEvent, error)
}

// GateReader is the driven port that reads, for the gate of a project, the heads of its branches and the tooling paths a
// branch changed.
type GateReader interface {
	DefaultHead(ctx context.Context, project string) (branch, sha string, err error)
	Head(ctx context.Context, project, branch string) (sha string, found bool, err error)
	Tooling(ctx context.Context, project, head, main string) ([]string, error)
}

// MergeRecords is the driven port that keeps the merge record on the link of a merge run. Only the links where
// BeginMerge wrote a branch hold a record: any other link gives found == false, is absent from PendingMerges, and
// RecordMerge returns false for it.
type MergeRecords interface {
	// BeginMerge writes the branch, the head, the base, the image and the attempt of the merge run, and appends e, in one
	// transaction.
	BeginMerge(ctx context.Context, run domain.RunID, branch, head, base, image string, attempt int, e domain.GateEvent) error
	// RecordMerge writes the outcome of r and appends e, in one transaction, when the link has no outcome yet or reads
	// verified and r does not. recorded is false otherwise, and nothing is written.
	RecordMerge(ctx context.Context, run domain.RunID, r MergeRecord, e domain.GateEvent) (recorded bool, err error)
	MergeOf(ctx context.Context, run domain.RunID) (MergeRecord, bool, error)
	// PendingMerges lists the records without outcome.
	PendingMerges(ctx context.Context) ([]MergeRecord, error)
}

// MergeRequests is the driven port that merges a tested branch into the default branch of a project, through its merge
// request on the forge.
type MergeRequests interface {
	// State says whether commit is already on the default branch; mergedCommit is commit when merged is true.
	State(ctx context.Context, project, branch, commit string) (merged bool, mergedCommit string, err error)
	// Open returns the open merge request of branch into the default branch, opened when none is open.
	Open(ctx context.Context, project, branch string) (number int, err error)
	// MergeAt merges the merge request number at commit and returns the commit now at the head of the default branch.
	MergeAt(ctx context.Context, project string, number int, commit string) (mergedCommit string, err error)
}

// RunLink is a run linked to an item, with its kind. An empty Kind is a link stored before the kind existed.
type RunLink struct {
	Run  domain.RunID
	Kind domain.RunKind
}

// StartSpec is a run to start: a workflow of a project, with its inputs.
type StartSpec struct {
	Project, Workflow string
	Inputs            map[string]string
	StackRef          string // the commit the stack of the run is read at; empty: the head of the stack branch
}

// OperatorRun is a run the operator started: its identifier and Document, the body of the 201 answer of the operator, as is.
type OperatorRun struct {
	ID       domain.RunID
	Document []byte
	Image    string // the image of the stack of the run; empty without a stack
}

// RunStarter is the driven port that starts a run at the operator. Cancel stops one that was started but could not be linked.
type RunStarter interface {
	Start(ctx context.Context, spec StartSpec) (OperatorRun, error)
	Cancel(ctx context.Context, run domain.RunID) error
}

// RunCanceller is the driven port that serves a person who cancels a run. The compensation of a run that could not be
// linked stays on RunStarter.Cancel.
type RunCanceller interface {
	CancelRun(ctx context.Context, run domain.RunID) error
}

// RunActivity is the driven port that says whether a run is active. Active is true while the operator lists the run
// queued, starting or running, and false for any other state or a run it does not list.
type RunActivity interface {
	Active(ctx context.Context, run domain.RunID) (bool, error)
}

// RunItems is the driven port that says which item a run works on, for a request that does not name it.
type RunItems interface {
	ItemOf(ctx context.Context, run domain.RunID) (domain.ItemID, bool, error)
}

// Event is something the dashboard learns in real time (api/asyncapi.yaml): a request opened, answered or overdue, or the
// status of an item that changed.
type Event interface{ event() }

type RequestOpened struct {
	RequestID domain.RequestID
	ItemID    domain.ItemID
	RunID     domain.RunID
	Kind      domain.RequestKind
	Question  string
	Deadline  time.Time
	At        time.Time
}

type RequestAnswered struct {
	RequestID domain.RequestID
	ItemID    domain.ItemID
	RunID     domain.RunID
	At        time.Time
}

type RequestOverdue struct {
	RequestID domain.RequestID
	ItemID    domain.ItemID
	RunID     domain.RunID
	Kind      domain.RequestKind
	At        time.Time
}

type ItemStatusChanged struct {
	ItemID  domain.ItemID
	Status  domain.Status
	Blocked bool
	At      time.Time
}

func (RequestOpened) event()     {}
func (RequestAnswered) event()   {}
func (RequestOverdue) event()    {}
func (ItemStatusChanged) event() {}

// Events is the driven port that tells the dashboards what changed. A failure never fails the use case that caused it.
type Events interface {
	Publish(ctx context.Context, events []Event) error
}

// PastCost is the cost of a finished run: its total in micro-euros and its tokens.
type PastCost struct {
	TotalMicros, Tokens int64
}

// RunCosts is the driven port that reads the costs of the last finished runs of a workflow on a project, newest first.
type RunCosts interface {
	Recent(ctx context.Context, project, workflow string, limit int) ([]PastCost, error)
}

// FavoriteClients is the driven port that keeps the clients (owners of repositories) marked as favorites on this dashboard.
// An owner compares without case, as on the forge: adding a favorite twice keeps the first spelling; removing an owner that is
// not a favorite changes nothing.
type FavoriteClients interface {
	Add(ctx context.Context, owner string, at time.Time) error
	Remove(ctx context.Context, owner string) error
	// All lists the favorite owners, sorted by name.
	All(ctx context.Context) ([]string, error)
}
