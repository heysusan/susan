package wiring

import (
	"context"
	"errors"
	"log/slog"
	"slices"

	projapp "github.com/gplanchat/susan/internal/projects/application"
	projdomain "github.com/gplanchat/susan/internal/projects/domain"
	"github.com/gplanchat/susan/internal/projects/ui/httpapi"
)

// RunInfo is what the dashboard reads of a run of the operator. State is the state word of the operator ("queued", "starting",
// "running", "completed", "failed", "cancelled", "lost").
type RunInfo struct {
	ID, Project, Workflow, State string
	Warnings                     []StackWarning // what the pod does not carry of the stack, when the run has one
	Document                     []byte         // the body of the 201 answer of the operator to a submission, as is
	CancelCause                  string         // why the run was asked to stop ("requested", "budget"); empty for a run never cancelled
	Push                         Push           // what the workspace did of the branch of the clone, once the run ended
	PushMessage                  string         // the message of the push report; "tree_mismatch: ..." for a tree verdict
	FailedStep                   string         // the name of the last step whose status is failed, empty when none failed
}

// Push is what the workspace did of the current branch of the clone at the end of a run, and the commit it pushed.
type Push struct{ Status, Commit string }

// StackWarning is a feature of the stack that the pod of the run does not carry.
type StackWarning struct{ Severity, Service, Feature, Reason, Detail string }

// ResumeRequest asks for a run that takes up Predecessor, from the step From, with Inputs (the answer) as its only inputs.
type ResumeRequest struct {
	Project, Workflow string
	Predecessor, From string
	Inputs            map[string]string
	Stack             *Stack // nil: the run has no services beside its agent
}

// SubmitRequest asks for a run of a workflow.
type SubmitRequest struct {
	Project, Workflow string
	Inputs            map[string]string
	Stack             *Stack // nil: the run has no services beside its agent
}

// Operator is what the adapters use of the operator, over its HTTP API.
type Operator interface {
	// Submit asks for a run of a workflow.
	Submit(ctx context.Context, req SubmitRequest) (RunInfo, error)
	// Run reads a run. found is false for a run it does not know.
	Run(ctx context.Context, id string) (info RunInfo, found bool, err error)
	Resume(ctx context.Context, req ResumeRequest) (RunInfo, error)
	Cancel(ctx context.Context, id string) error
}

// TokenChecker is the check of the run tokens of the operator.
type TokenChecker interface {
	Valid(run, presented string) bool
}

// Auth lends the tokens of the operator to the HTTP API of projects: a run speaks with the token the operator made for it.
type Auth struct{ Tokens TokenChecker }

var _ httpapi.RunAuth = Auth{}

func (a Auth) Valid(run, token string) bool { return a.Tokens.Valid(run, token) }

// Relay answers for the runs of the operator on the routes of a run.
//
// The tokens of a step are not recorded from here: they reach the operator through the stream of the run, and recording
// the report as well would count them twice. Usage only says whether the run exists.
type Relay struct{ Op Operator }

var _ httpapi.RunRelay = Relay{}

func (r Relay) Usage(ctx context.Context, run string, _ httpapi.RunUsage) (bool, error) {
	_, found, err := r.Op.Run(ctx, run)
	return found, err
}

// RunActivity says whether a run is active at the operator: listed queued, starting or running.
type RunActivity struct{ Op Operator }

var _ projapp.RunActivity = RunActivity{}

func (a RunActivity) Active(ctx context.Context, run projdomain.RunID) (bool, error) {
	info, found, err := a.Op.Run(ctx, string(run))
	if err != nil || !found {
		return false, err
	}
	switch info.State {
	case "queued", "starting", "running":
		return true, nil
	}
	return false, nil
}

// Facts tells whether an item has started: one of its work runs left the queue. A drafting link is skipped without asking the
// operator. A link stored before the kind existed gets the kind of the workflow of its run the first time the operator lists
// that run; a run the operator does not list counts as a work run that left the queue and its link keeps no kind. When the last
// work run the operator lists was cancelled for budget, the evidence carries StoppedForBudget and that run does not count as
// started. A merge link never starts the item and is read without the operator: only a merged outcome of a build branch of
// the change (projdomain.ChangeBranches) gives a merged pull request (design D5, D6).
// The newest merge link of a build or drafting branch gives Verified when it is verified, or when it has no outcome yet and
// the link before it is a main_moved link of the same branch (design D7).
type Facts struct {
	Links interface {
		projapp.RunLinks
		projapp.MergeRecords
	}
	Op Operator
}

var _ projapp.FactSource = Facts{}

func (f Facts) Facts(ctx context.Context, item *projdomain.Item) (projdomain.Evidence, error) {
	links, err := f.Links.LinksOf(ctx, item.ID())
	if err != nil {
		return projdomain.Evidence{}, err
	}
	// The links are read from the last: the last counted run the operator lists decides StoppedForBudget, and an earlier run
	// that left the queue starts the item. Once both are known, no other work run is read: each read is a call to the
	// operator. The merge links are all read, without the operator.
	var out projdomain.Evidence
	var last bool
	gateBranches := append(projdomain.ChangeBranches(item.Change()), "docs/propose-"+item.Change())
	var merges int
	var newestBranch string
	var newestPending bool
	for i := len(links) - 1; i >= 0; i-- {
		link := links[i]
		if link.Kind == projdomain.DraftingRun {
			continue
		}
		if link.Kind == projdomain.MergeRun {
			merge, found, err := f.Links.MergeOf(ctx, link.Run)
			if err != nil {
				return projdomain.Evidence{}, err
			}
			out.PRMerged = out.PRMerged || found && merge.Outcome == projdomain.MergeMerged && slices.Contains(projdomain.ChangeBranches(item.Change()), merge.Branch)
			if found {
				// Verified reads the newest merge link: verified, or without outcome right after a main_moved link of its branch.
				switch merges++; merges {
				case 1:
					newestBranch = merge.Branch
					if slices.Contains(gateBranches, merge.Branch) {
						out.Verified = merge.Outcome == projdomain.MergeVerified
						newestPending = merge.Outcome == ""
					}
				case 2:
					out.Verified = out.Verified || newestPending && merge.Branch == newestBranch && merge.Outcome == projdomain.MergeMainMoved
				}
			}
			continue
		}
		if out.Started && last {
			continue // ponytail: started and the last run are known, only the merge links that remain are still read
		}
		info, found, err := f.Op.Run(ctx, string(link.Run))
		if err != nil {
			return projdomain.Evidence{}, err
		}
		if link.Kind == "" {
			if !found {
				out.Started = true
				continue
			}
			kind := projdomain.KindOfWorkflow(info.Workflow)
			if err := f.Links.Classify(ctx, link.Run, kind); err != nil {
				return projdomain.Evidence{}, err
			}
			if kind == projdomain.DraftingRun || kind == projdomain.MergeRun {
				continue
			}
		}
		if !found {
			continue
		}
		left := info.State != "queued"
		if last {
			// A run before the last counted one: leaving the queue starts the item, even when it was cancelled for budget.
			if left {
				out.Started = true
			}
			continue
		}
		last = true
		out.StoppedForBudget = info.CancelCause == "budget"
		if left && !out.StoppedForBudget {
			out.Started = true
		}
	}
	return out, nil
}

// Resumer resumes a suspended run in a new run of the operator. Stacks is optional, as for Starter: the operator releases the
// stack of a run at its end, so a resumed run gets the stack of its project read again, or none.
type Resumer struct {
	Links  projapp.RunLinks
	Op     Operator
	Stacks StackSource
}

var _ projapp.Resumer = Resumer{}

// Resume asks the operator for a run that takes up the last run of the chain of order.Run, from order.Step, with the answer as
// its input, and links it to the same item and root. The operator creates the pod before the link exists, and a pod needs
// seconds to start, so the link is there before the new run first speaks. When linking fails, the new run is cancelled and the
// error says so: the request stays answered and can be resumed again.
func (r Resumer) Resume(ctx context.Context, order projapp.ResumeOrder) error {
	latest, found, err := r.Links.Latest(ctx, order.Run)
	if err != nil {
		return err
	}
	if !found {
		return &RunNotLinkedError{Run: order.Run}
	}
	item, found, err := r.Links.ItemOf(ctx, latest)
	if err != nil {
		return err
	}
	if !found {
		return &RunNotLinkedError{Run: latest}
	}
	previous, found, err := r.Op.Run(ctx, string(latest))
	if err != nil {
		return err
	}
	if !found {
		return &RunNotLinkedError{Run: latest}
	}
	// The new run takes the kind of the root link; a root stored before the kind gets the kind of the workflow it resumes.
	links, err := r.Links.LinksOf(ctx, item)
	if err != nil {
		return err
	}
	kind := projdomain.KindOfWorkflow(previous.Workflow)
	for _, link := range links {
		if link.Run == order.Run && link.Kind != "" {
			kind = link.Kind
		}
	}
	request := ResumeRequest{
		Project: previous.Project, Workflow: previous.Workflow, Predecessor: string(latest), From: order.Step, Inputs: order.Inputs,
	}
	if r.Stacks != nil {
		if request.Stack, err = r.Stacks.Stack(ctx, previous.Project); err != nil {
			return err
		}
	}
	started, err := r.Op.Resume(ctx, request)
	if err != nil {
		return err
	}
	if err := r.Links.Link(ctx, projdomain.RunID(started.ID), item, order.Run, kind); err != nil {
		return &LinkFailedError{Run: projdomain.RunID(started.ID), Err: errors.Join(err, r.Op.Cancel(ctx, started.ID))}
	}
	return nil
}

// RunNotLinkedError means the dashboard knows no run for the chain to resume.
type RunNotLinkedError struct{ Run projdomain.RunID }

func (*RunNotLinkedError) Error() string {
	return "The dashboard has no run to resume for this request."
}

// LinkFailedError means the new run could not be linked to its item; it was cancelled. Run is its identifier.
type LinkFailedError struct {
	Run projdomain.RunID
	Err error
}

func (*LinkFailedError) Error() string {
	return "The resumed run could not be linked to its item and was cancelled: resume the request again."
}
func (e *LinkFailedError) Unwrap() error { return e.Err }

// Starter starts the runs of the items at the operator. Stacks is optional: without it, runs have no services beside their agent.
// Projects and Preparer go together and are optional: with them, the run of a repository "owner/name" goes to the project
// that holds it, prepared at its first run; without them, the project of the run goes to the operator as is.
type Starter struct {
	Op       Operator
	Stacks   StackSource
	Projects ProjectDirectory
	Preparer RepositoryPreparer
	Log      *slog.Logger
}

var _ projapp.RunStarter = Starter{}

func (s Starter) Start(ctx context.Context, spec projapp.StartSpec) (projapp.OperatorRun, error) {
	project, err := s.clusterProject(ctx, spec.Project)
	if err != nil {
		return projapp.OperatorRun{}, err
	}
	request := SubmitRequest{Project: project, Workflow: spec.Workflow, Inputs: spec.Inputs}
	if s.Stacks != nil {
		var stack *Stack
		if spec.StackRef != "" {
			stack, err = s.Stacks.StackAt(ctx, project, spec.StackRef)
		} else {
			stack, err = s.Stacks.Stack(ctx, project)
		}
		if err != nil {
			return projapp.OperatorRun{}, err
		}
		request.Stack = stack
	}
	info, err := s.Op.Submit(ctx, request)
	if err != nil {
		return projapp.OperatorRun{}, err
	}
	if s.Log != nil {
		for _, w := range info.Warnings {
			s.Log.Warn("the pod of a run does not carry a feature of its stack", "run", info.ID, "service", w.Service, "feature", w.Feature, "reason", w.Reason)
		}
	}
	run := projapp.OperatorRun{ID: projdomain.RunID(info.ID), Document: info.Document}
	if request.Stack != nil {
		run.Image = request.Stack.Image
	}
	return run, nil
}

func (s Starter) Cancel(ctx context.Context, run projdomain.RunID) error {
	return s.Op.Cancel(ctx, string(run))
}
