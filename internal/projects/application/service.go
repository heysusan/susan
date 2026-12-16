package application

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"sync"
	"time"

	"github.com/gplanchat/susan/internal/projects/domain"
)

var (
	errNoStateStore = errors.New("no state store is wired")
	errNoRunStarter = errors.New("no run starter is wired")
)

// Settings are the per-project values of the requests (section of .awf/factory.json).
type Settings struct {
	BaseURL string                               // where the answer page lives; the notification links to BaseURL/requests?request=<id>
	Delays  map[domain.RequestKind]time.Duration // time before a request expires, per kind
	// AgentTickets is how many items agents may create. Sprints belong to project-tracking: until they exist the count is
	// every item an agent ever created.
	AgentTickets int
	Acceptors    []string // the people who may merge a gated project
	SSO          bool     // the dashboard sits behind the sign-in of the forge
}

// Service holds the use cases of the requests and the status of the items.
type Service struct {
	Items     ItemRepository
	Requests  RequestRepository
	Facts     FactSource
	Resumer   Resumer
	Runs      RunStarter   // needed by StartRun
	Canceller RunCanceller // needed by CancelRun
	Links     RunLinks     // needed by StartRun; optional for the runs of an item
	States    StateStore   // optional: when set, a resumption waits for the state file of the run
	Notifier  Notifier
	Settings  Settings
	Now       func() time.Time
	Log       *slog.Logger

	Validator     ChangeValidator      // needed by ConfirmItem
	Confirmations Confirmations        // needed by ConfirmItem
	IDs           IDs                  // needed by CreateItem
	RunItems      RunItems             // optional: the item of a run that deposits without naming it
	Events        Events               // optional: real-time updates for the dashboard
	Progress      ChangeProgressReader // nil: items are read without progress
	Reviews       ReviewRecordReader   // nil: ItemReview fails with a *StorageError
	Waivers       WaiverRepository     // needed by GrantWaiver and ListWaivers
	// Branches gives the build branch of an item on the forge (ForgeFacts); nil: items are read without it.
	Branches interface {
		BuildBranch(item *domain.Item) (BuildBranch, bool)
	}
	Costs         RunCosts         // nil until usage-costing provides a source
	Budgets       Budgets          // optional: the budget routes answer 500 internal_error without it
	Activity      RunActivity      // nil: no check of an active run
	MergeRequests MergeRequests    // needed by FinishMerge
	MergeRecords  MergeRecords     // needed by StartMerge and FinishMerge; nil: ItemView.LastMerge stays nil
	BranchHeads   BranchHeadReader // needed by StartMerge
	GateEvents    GateEvents       // needed by StartMerge and FinishMerge
	GateReader    GateReader       // needed by StartMerge and FinishMerge
	// Gated says whether a project is gated. Nil: no project is gated.
	Gated func(project string) bool
	// ProjectName gives the project of a reference, for the gate streams. Nil: the reference unchanged.
	ProjectName func(ref string) string
	// Directory gives the repository of a registered project, for the client of an item. Nil: only a project named
	// "owner/name" has a repository.
	Directory *ProjectDirectory
	// Catalog gives the milestones of the repositories. Nil: an item cannot be attached to a milestone.
	Catalog *RepositoryCatalog
	// RunFacts reads the runs as the dashboard lists them, for the columns of the board and the summary of the clients.
	// Nil: every run counts as not listed.
	RunFacts RunStatuses
	// Favorites keeps the favorite clients. Nil: no client is a favorite, and marking one fails.
	Favorites FavoriteClients

	alerted   map[domain.RequestID]bool // ponytail: kept in memory, so a restart alerts once more; persist it if that annoys
	answering sync.Mutex                // ponytail: one control plane process, so a lock makes the first answer win; a second process needs a conditional update
	// ponytail: one process and one mutex for every run order; several instances need a unique constraint on (project, change)
	starting sync.Mutex
}

// DepositCommand is a question that a run asks you. State is the state file of the run, kept for the resumption.
type DepositCommand struct {
	Item        domain.ItemID
	Run         domain.RunID
	QuestionID  string
	Kind        domain.RequestKind
	Question    string
	Options     []string
	Recommended string
	ResumeStep  string
	State       []byte
}

// Deposit records a request and the state file of its run, which suspends the run and puts the item in awaiting-answer. A
// second deposit of the same question (from the plugin and from the step output) returns the first request and created
// false, and changes nothing.
func (s *Service) Deposit(ctx context.Context, c DepositCommand) (request *domain.Request, created bool, err error) {
	if c.Item == "" && s.RunItems != nil {
		item, found, err := s.RunItems.ItemOf(ctx, c.Run)
		if err != nil {
			return nil, false, &StorageError{Op: "deposit a request", Err: err}
		}
		if !found {
			return nil, false, &RunHasNoItemError{Run: c.Run}
		}
		c.Item = item
	}
	id := domain.RequestID(string(c.Run) + "/" + c.QuestionID)
	if existing, found, err := s.Requests.FindByQuestion(ctx, c.Run, c.QuestionID); err != nil {
		return nil, false, &StorageError{Op: "deposit a request", Err: err}
	} else if found {
		return existing, false, nil
	}
	if _, found, err := s.Items.Find(ctx, c.Item); err != nil {
		return nil, false, &StorageError{Op: "deposit a request", Err: err}
	} else if !found {
		return nil, false, &ItemNotFoundError{ItemID: c.Item}
	}
	if !c.Kind.Valid() {
		return nil, false, &domain.UnknownRequestKindError{Value: string(c.Kind)}
	}
	delay, ok := s.Settings.Delays[c.Kind]
	if !ok {
		return nil, false, &NoDelayError{Kind: c.Kind}
	}
	previous, err := s.Requests.ByRun(ctx, c.Run)
	if err != nil {
		return nil, false, &StorageError{Op: "deposit a request", Err: err}
	}
	asked := s.Now()
	request, err = domain.NewRequest(domain.RequestSpec{
		ID: id, Item: c.Item, Run: c.Run, QuestionID: c.QuestionID, Kind: c.Kind, Question: c.Question, Options: c.Options,
		Recommended: c.Recommended, ResumeStep: c.ResumeStep, Sequence: len(previous) + 1, Deadline: asked.Add(delay),
		AskedAt: asked,
	})
	if err != nil {
		return nil, false, err
	}
	if err := s.Requests.Deposit(ctx, request, c.State); err != nil {
		return nil, false, &StorageError{Op: "deposit a request", Err: err}
	}
	if err := s.Notifier.Notify(ctx, s.notification(request)); err != nil {
		// The request is recorded and visible in the view; only the link failed to reach you.
		s.logger().Error("notification not sent", "request", request.ID(), "error", &NotifyFailedError{RequestID: request.ID(), Err: err})
	}
	s.publish(ctx, RequestOpened{RequestID: request.ID(), ItemID: request.Item(), RunID: request.Run(), Kind: request.Kind(), Question: request.Question(), Deadline: request.Deadline(), At: s.Now()}, s.statusEvent(ctx, request.Item()))
	return request, true, nil
}

func (s *Service) logger() *slog.Logger {
	if s.Log == nil {
		return slog.Default()
	}
	return s.Log
}

// Status computes the status of an item from the facts, its requests, its tasks and its blockers.
func (s *Service) Status(ctx context.Context, id domain.ItemID) (domain.Computed, error) {
	item, found, err := s.Items.Find(ctx, id)
	if err != nil {
		return domain.Computed{}, &StorageError{Op: "compute a status", Err: err}
	}
	if !found {
		return domain.Computed{}, &ItemNotFoundError{ItemID: id}
	}
	e, err := s.evidence(ctx, item, map[domain.ItemID]bool{})
	if err != nil {
		return domain.Computed{}, err
	}
	for _, b := range item.BlockedBy() {
		blocker, found, err := s.Items.Find(ctx, b)
		if err != nil {
			return domain.Computed{}, &StorageError{Op: "compute a status", Err: err}
		}
		if !found {
			continue // a blocker that no longer exists blocks nothing
		}
		be, err := s.evidence(ctx, blocker, map[domain.ItemID]bool{})
		if err != nil {
			return domain.Computed{}, err
		}
		e.Blockers = append(e.Blockers, domain.ComputeStatus(blocker, be).Status)
	}
	return domain.ComputeStatus(item, e), nil
}

// evidence gathers the facts, the open requests and, for an Epic, the statuses of its Tasks. visited stops a loop of parents.
func (s *Service) evidence(ctx context.Context, item *domain.Item, visited map[domain.ItemID]bool) (domain.Evidence, error) {
	e, err := s.Facts.Facts(ctx, item)
	if err != nil {
		return e, &StorageError{Op: "compute a status", Err: err}
	}
	requests, err := s.Requests.ByItem(ctx, item.ID())
	if err != nil {
		return e, &StorageError{Op: "compute a status", Err: err}
	}
	e.OpenRequests = 0
	for _, r := range requests {
		if r.State() == domain.RequestOpen {
			e.OpenRequests++
		}
	}
	e.Blockers, e.Tasks = nil, nil
	if item.Type() != domain.Epic || visited[item.ID()] {
		return e, nil
	}
	visited[item.ID()] = true
	children, err := s.Items.ByParent(ctx, item.ID())
	if err != nil {
		return e, &StorageError{Op: "compute a status", Err: err}
	}
	for _, child := range children {
		ce, err := s.evidence(ctx, child, visited)
		if err != nil {
			return e, err
		}
		e.Tasks = append(e.Tasks, domain.ComputeStatus(child, ce).Status)
	}
	return e, nil
}

// Answer records your answer, once, and orders the resumption of the run with the answer as input reponse_<rank>. The first
// answer stands; a second one returns AlreadyAnsweredError. When the resumption fails the answer stays recorded and the
// error is a ResumeFailedError: Resume retries it.
func (s *Service) Answer(ctx context.Context, id domain.RequestID, response string) error {
	s.answering.Lock()
	request, found, err := s.Requests.Find(ctx, id)
	if err == nil && found {
		if err = request.Answer(response, s.Now()); err == nil {
			err = s.Requests.Save(ctx, request)
			if err != nil {
				err = &StorageError{Op: "answer a request", Err: err}
			}
		}
	} else if err != nil {
		err = &StorageError{Op: "answer a request", Err: err}
	}
	s.answering.Unlock()
	if err != nil {
		return err
	}
	if !found {
		return &RequestNotFoundError{RequestID: id}
	}
	s.publish(ctx, RequestAnswered{RequestID: request.ID(), ItemID: request.Item(), RunID: request.Run(), At: s.Now()}, s.statusEvent(ctx, request.Item()))
	return s.resume(ctx, request)
}

// Resume orders again the resumption of the run of an answered request, after a ResumeFailedError.
func (s *Service) Resume(ctx context.Context, id domain.RequestID) error {
	request, found, err := s.Requests.Find(ctx, id)
	if err != nil {
		return &StorageError{Op: "resume a run", Err: err}
	}
	if !found {
		return &RequestNotFoundError{RequestID: id}
	}
	if request.State() != domain.RequestAnswered {
		return &NotAnsweredError{RequestID: id}
	}
	return s.resume(ctx, request)
}

// StartRun starts a run of a workflow for an item and links the run to it, so that the questions of the run reach the item. The
// item must exist. A run that cannot be linked is cancelled.
func (s *Service) StartRun(ctx context.Context, item domain.ItemID, spec StartSpec) (domain.RunID, error) {
	if s.Runs == nil || s.Links == nil {
		return "", &StorageError{Op: "start a run", Err: errNoRunStarter}
	}
	if err := reservedInput(spec.Inputs); err != nil {
		return "", err
	}
	if err := checkDrafting(spec.Workflow, spec.Inputs); err != nil {
		return "", err
	}
	found, ok, err := s.Items.Find(ctx, item)
	if err != nil {
		return "", &StorageError{Op: "start a run", Err: err}
	} else if !ok {
		return "", &ItemNotFoundError{ItemID: item}
	}
	if err := s.checkNoActiveRun(ctx, item); err != nil {
		return "", err
	}
	if spec.Inputs, err = s.withWaivers(ctx, found.Project(), found.Change(), spec.Inputs); err != nil {
		return "", err
	}
	started, _, err := s.startAndLink(ctx, spec, func(context.Context, domain.RunID) (domain.ItemID, error) { return item, nil })
	if failed, ok := errors.AsType[*StartFailedError](err); ok {
		failed.Item = item
	}
	return started.ID, err
}

// checkNoActiveRun returns a RunActiveError when the last run linked to item is still active. A nil Activity checks
// nothing.
func (s *Service) checkNoActiveRun(ctx context.Context, item domain.ItemID) error {
	if s.Activity == nil {
		return nil
	}
	linked, err := s.Links.LinksOf(ctx, item)
	if err != nil {
		return &StorageError{Op: "list the runs of an item", Err: err}
	}
	if len(linked) == 0 {
		return nil
	}
	last := linked[len(linked)-1].Run
	active, err := s.Activity.Active(ctx, last)
	if err != nil {
		return &RunStateUnreadError{Run: last, Err: err}
	}
	if active {
		return &RunActiveError{Item: item, Run: last}
	}
	return nil
}

// startAndLink starts a run, asks resolve for its item, then links the run to it. A run whose item cannot be resolved or
// linked is cancelled; an ItemAmbiguousError or ItemMismatchError of resolve carries the failure of that cancellation.
func (s *Service) startAndLink(ctx context.Context, spec StartSpec, resolve func(ctx context.Context, run domain.RunID) (domain.ItemID, error)) (OperatorRun, domain.ItemID, error) {
	started, err := s.Runs.Start(ctx, spec)
	if err != nil {
		return OperatorRun{}, "", &StartFailedError{Err: err}
	}
	run := started.ID
	item, err := resolve(ctx, run)
	var ambiguous *ItemAmbiguousError
	var mismatch *ItemMismatchError
	switch {
	case errors.As(err, &ambiguous):
		ambiguous.Err = s.Runs.Cancel(ctx, run)
		return OperatorRun{}, "", ambiguous
	case errors.As(err, &mismatch):
		mismatch.Err = s.Runs.Cancel(ctx, run)
		return OperatorRun{}, "", mismatch
	case err == nil:
		err = s.Links.Link(ctx, run, item, run, domain.KindOfWorkflow(spec.Workflow))
	}
	if err != nil {
		return OperatorRun{}, "", &RunNotLinkedError{Item: item, Run: run, Err: errors.Join(err, s.Runs.Cancel(ctx, run))}
	}
	return started, item, nil
}

// PutState keeps the state file of a run, sent by nexus-collector when awf stops. It replaces the previous file.
func (s *Service) PutState(ctx context.Context, run domain.RunID, data []byte) error {
	if s.States == nil {
		return &StorageError{Op: "store a state file", Err: errNoStateStore}
	}
	if err := s.States.Put(ctx, run, data); err != nil {
		return &StorageError{Op: "store a state file", Err: err}
	}
	return nil
}

// StateOf returns the state file of a run, for the pod that resumes it. An empty file counts as missing: the deposit of a
// request creates it before nexus-collector sends the real one.
func (s *Service) StateOf(ctx context.Context, run domain.RunID) ([]byte, error) {
	if s.States == nil {
		return nil, &StorageError{Op: "read a state file", Err: errNoStateStore}
	}
	data, found, err := s.States.State(ctx, run)
	if err != nil {
		return nil, &StorageError{Op: "read a state file", Err: err}
	}
	if !found || len(data) == 0 {
		return nil, &StateNotFoundError{Run: run}
	}
	return data, nil
}

func (s *Service) resume(ctx context.Context, q *domain.Request) error {
	if s.States != nil {
		state, found, err := s.States.State(ctx, q.Run())
		if err != nil {
			return &StorageError{Op: "resume a run", Err: err}
		}
		if !found || len(state) == 0 {
			return &ResumeFailedError{RequestID: q.ID(), Err: &StateNotReceivedError{Run: q.Run()}}
		}
	}
	var project, change string
	item, found, err := s.Items.Find(ctx, q.Item())
	if err != nil {
		return &StorageError{Op: "resume a run", Err: err}
	}
	if found {
		project, change = item.Project(), item.Change()
	}
	inputs, err := s.withWaivers(ctx, project, change, map[string]string{fmt.Sprintf("reponse_%d", q.Sequence()): q.Response()})
	if err != nil {
		return err
	}
	order := ResumeOrder{Run: q.Run(), Step: q.ResumeStep(), Inputs: inputs}
	if err := s.Resumer.Resume(ctx, order); err != nil {
		return &ResumeFailedError{RequestID: q.ID(), Err: err}
	}
	return nil
}

// ExpireDue handles the open requests whose deadline passed. A reversible request with a recommended option gets that option
// as its answer, and the run resumes. Any other one stays open and raises one alert, until you answer. It goes on after a
// failure and returns all of them.
func (s *Service) ExpireDue(ctx context.Context) error {
	open, err := s.Requests.Open(ctx)
	if err != nil {
		return &StorageError{Op: "expire the requests", Err: err}
	}
	var failures []error
	for _, q := range open {
		if !q.Due(s.Now()) {
			continue
		}
		if q.Kind().Reversible() && q.Recommended() != "" {
			if err := s.Answer(ctx, q.ID(), q.Recommended()); err != nil {
				failures = append(failures, err)
			}
			continue
		}
		if err := s.alert(ctx, q); err != nil {
			failures = append(failures, err)
		}
	}
	return errors.Join(failures...)
}

func (s *Service) alert(ctx context.Context, q *domain.Request) error {
	s.answering.Lock()
	if s.alerted == nil {
		s.alerted = map[domain.RequestID]bool{}
	}
	already := s.alerted[q.ID()]
	s.alerted[q.ID()] = true
	s.answering.Unlock()
	if already {
		return nil
	}
	s.publish(ctx, RequestOverdue{RequestID: q.ID(), ItemID: q.Item(), RunID: q.Run(), Kind: q.Kind(), At: s.Now()})
	n := s.notification(q)
	n.Overdue = true
	if err := s.Notifier.Notify(ctx, n); err != nil {
		s.answering.Lock()
		delete(s.alerted, q.ID()) // the alert did not go out: try again at the next pass
		s.answering.Unlock()
		return &NotifyFailedError{RequestID: q.ID(), Err: err}
	}
	return nil
}

func (s *Service) notification(q *domain.Request) Notification {
	return Notification{RequestID: q.ID(), Kind: q.Kind(), Question: q.Question(), Link: s.Settings.BaseURL + "/requests?request=" + url.QueryEscape(string(q.ID()))}
}
