package application

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"sort"
	"sync"
	"time"

	"github.com/gplanchat/susan/internal/operator/domain"
)

// Config sets the limits and the clock of silence. An agent that sends nothing for LostAfterIntervals heartbeat
// intervals is lost.
type Config struct {
	Limits             domain.Limits
	HeartbeatInterval  time.Duration
	LostAfterIntervals int
	// CatchUp says that the workloads keep a journal that outlives them: a run whose workload ended without an
	// acknowledged result then waits for a catch-up to deliver the journal before it is decided.
	CatchUp bool
	Logger  *slog.Logger
}

type Deps struct {
	Runs     RunRepository
	Projects Projects
	Executor Executor
	Vault    InputVault
	// Stacks, Converter and Credentials may be nil: a request with a stack is then refused with a *StackUnsupportedError.
	Stacks      StackVault
	Converter   StackConverter
	Credentials Credentials
	// ClusterKey and ProjectModels may be nil: a project that uses the key of the cluster is then not brought up to date
	// before its run.
	ClusterKey    ClusterModelCredential
	ProjectModels ProjectModels
	// Images may be nil: the image a project declares for its agent is then not checked before the run.
	Images  Images
	Usage   UsageRepository
	Channel AgentChannel
	// Requests and States may be nil: a request or a state file then stays unacknowledged, with a *PortUnsetError.
	Requests Requests
	States   StateFiles
	// Reports may be nil: a token report then stays unacknowledged, with a *PortUnsetError.
	Reports Reports
	// Rejections may be nil when the repository cannot hold an invalid resource.
	Rejections Rejections
	// Workloads may be nil: a silent run is then lost without asking the cluster how its workload ended.
	Workloads Workloads
	// Reserver may be nil: the run then records no reservation (Docker).
	Reserver Reserver
	// Budgets and Spending may be nil: the operator then runs no budget check.
	Budgets  BudgetStore
	Spending Spending
	IDs      IDs
	Clock    func() time.Time
}

// Operator runs the use cases. One mutex serializes them: the state of the queue is one decision at a time.
// ponytail: a single lock, per-project locks if the operator ever handles enough runs for it to matter.
type Operator struct {
	cfg Config
	d   Deps
	log *slog.Logger
	mu  sync.Mutex

	stepMu      sync.Mutex // guards stepApplied; separate from mu so that a limited event never waits for a slow write
	stepApplied map[domain.RunID]time.Time
	// keys remembers the plugin events already received, per run; lost on restart, which Run.Observe tolerates.
	keys map[domain.RunID]map[string]struct{}
	// changes remembers the last change of each step, per run, so that one change reported by two emitters counts once.
	changes map[domain.RunID]*domain.Transitions
}

func New(cfg Config, d Deps) *Operator {
	if cfg.HeartbeatInterval <= 0 {
		cfg.HeartbeatInterval = 10 * time.Second
	}
	if cfg.LostAfterIntervals <= 0 {
		cfg.LostAfterIntervals = 3
	}
	log := cfg.Logger
	if log == nil {
		log = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	return &Operator{cfg: cfg, d: d, log: log}
}

// RequestRun is a request to run a workflow in a project. The input values go to the vault, never into the run.
type RequestRun struct {
	Project  domain.ProjectID
	Workflow string
	Inputs   domain.Inputs
	// Resume, when set, makes the run take up a suspended one instead of starting the workflow. Inputs then hold the answer.
	Resume *domain.Resume
	// Stack, when set, gives the run the services of the project's stack; it is converted and checked at the request.
	Stack *domain.Stack
}

// View is a run with its rank in the queue of its project (0 when it is not queued).
type View struct {
	Run           *domain.Run
	QueuePosition int
	// Warnings are what the pod does not carry of the stack of the run; empty without a stack, or once the run is over.
	Warnings []domain.Warning
}

// StepEvent is a step change reported by the agent.
type StepEvent struct {
	Seq    uint64
	Step   string
	Status string    // step.started, step.completed or step.failed; empty when the agent did not say
	At     time.Time // when the step began or ended; zero when the agent did not say
	// StartedAt is when a finished step began, when the emitter gives it with the end (the agent, from the state file).
	StartedAt time.Time
	Usage     *Usage // set when the step was an agent call
	// Output is the end of the output of a failed step, bounded and masked by the agent; empty otherwise.
	Output string
}

// Usage is the token use of an agent step, as the agent reports it. Provider and model may be empty.
type Usage struct {
	Provider, Model      string
	Total                uint64
	Input, Output, Cache uint64
	BreakdownKnown       bool
}

// Request is a question that a run asks a person.
type Request struct {
	QuestionID, Kind, Question string
	Options                    []string
	Recommended, ResumeStep    string
}

// UsageReport is the token use of a step, sent on its own (the report operation of the plugin).
type UsageReport struct {
	Step  string
	Usage Usage
}

// StateFile is the AWF state file of a run, whole. Valid is false when what the emitter sent does not match the digest
// it announced: the file is then not kept, and its number is taken so that the sequence goes on.
type StateFile struct {
	ExecutionID string
	Content     []byte
	Valid       bool
}

// LostRange is a range of sequence numbers that an emitter declares it can no longer send.
type LostRange struct{ First, Last uint64 }

// AgentMessage is a message of an emitter of a run. One of Hello, Heartbeat, Event, Result, Request, Usage, StateFile,
// PluginAbsent and Lost is set.
type AgentMessage struct {
	// Emitter is who speaks on the flow; empty means the agent. Origin is the emitter a collector relays for.
	Emitter, Origin domain.Emitter
	// Seq is the sequence number of the message for its emitter; 0 for a message that is neither acknowledged nor replayed
	// (hello, heartbeat, loss) and for the result of an emitter that does not number it. FirstSeq, when set, is the first
	// number this message stands for: the latest step event of a burst is applied for the ones before it.
	Seq, FirstSeq uint64
	// Earlier are the step events of a burst that Event stands for, oldest first: only Event moves the current step, but
	// every one of them enters the history of the steps.
	Earlier []StepEvent

	Hello        bool
	Heartbeat    bool
	Event        *StepEvent
	Result       *domain.Outcome
	Request      *Request
	Usage        *UsageReport
	StateFile    *StateFile
	PluginAbsent bool
	Lost         *LostRange
}

// Receipt is what the operator answers to a message: its verdict, and the last sequence number it holds for the emitter.
// A fresh message and a replay are acknowledged up to Last; for a gap, the emitter is asked to send again after Last.
type Receipt struct {
	Verdict domain.Verdict
	Last    uint64
}

func dep(port, op string, err error) error { return &DependencyError{Port: port, Op: op, Err: err} }

// Request accepts a run: it is queued, or starts at once when a slot is free.
func (o *Operator) Request(ctx context.Context, req RequestRun) (View, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	known, err := o.d.Projects.Known(ctx, req.Project)
	if err != nil {
		return View{}, dep("projects", "known", err)
	}
	if !known {
		return View{}, &UnknownProjectError{Project: req.Project}
	}
	if err := o.checkBudget(ctx, req.Project); err != nil {
		return View{}, err
	}
	var run *domain.Run
	if req.Resume != nil {
		run, err = domain.RequestResume(o.d.IDs.New(), req.Project, req.Workflow, req.Inputs.Names(), *req.Resume, o.d.Clock())
	} else {
		run, err = domain.Request(o.d.IDs.New(), req.Project, req.Workflow, req.Inputs.Names(), o.d.Clock())
	}
	if err != nil {
		return View{}, err
	}
	var stack *StackRecord
	if req.Stack != nil {
		if stack, err = o.checkStack(ctx, *req.Stack); err != nil {
			return View{}, err
		}
		if err := o.syncModelCredential(ctx, req.Project); err != nil {
			return View{}, err
		}
		if err := o.checkCredentials(ctx, req.Project); err != nil {
			return View{}, err
		}
		if err := o.checkImage(ctx, stack.Image); err != nil {
			return View{}, err
		}
	}
	// The inputs are stored first: a queued run without its inputs could not start.
	if err := o.d.Vault.Put(ctx, run.Project(), run.ID(), req.Inputs); err != nil {
		var refused *InvalidInputError
		if errors.As(err, &refused) {
			return View{}, err
		}
		return View{}, dep("vault", "put", err)
	}
	if stack != nil {
		if err := o.d.Stacks.Put(ctx, run.Project(), run.ID(), *stack); err != nil {
			o.release(ctx, run)
			return View{}, dep("stacks", "put", err)
		}
	}
	if err := o.d.Runs.Save(ctx, run); err != nil {
		o.release(ctx, run)
		return View{}, dep("runs", "save", err)
	}
	o.log.Info("run requested", "run", run.ID(), "project", run.Project(), "workflow", run.Workflow(), "inputs", run.InputNames())
	// The run is saved: the request succeeded. A pass that fails here is retried by the next one.
	if err := o.schedule(ctx); err != nil {
		o.log.Warn("scheduling failed after a request", "run", run.ID(), "cause", err.Error())
	}
	// The scheduling may have started the run through another instance of it: the view reads it again.
	current, err := o.find(ctx, run.ID())
	if err != nil {
		return View{}, err
	}
	return o.view(ctx, current)
}

// checkStack validates a stack, converts it and refuses it when a service has the error severity. Nothing is stored here.
func (o *Operator) checkStack(ctx context.Context, stack domain.Stack) (*StackRecord, error) {
	if o.d.Stacks == nil || o.d.Converter == nil || o.d.Credentials == nil {
		return nil, &StackUnsupportedError{}
	}
	if err := stack.Validate(); err != nil {
		return nil, err
	}
	env, err := o.d.Converter.Convert(ctx, stack)
	if err != nil {
		return nil, &StackConversionError{Err: err}
	}
	if err := env.Check(); err != nil {
		var refused *domain.RefusedError
		errors.As(err, &refused)
		return nil, &StackRefusedError{Warnings: refused.Warnings}
	}
	return &StackRecord{Repository: stack.Repository, Environment: env, Image: stack.Image}, nil
}

// checkImage refuses a run whose agent image is not in the registry of the cluster: its pod would never start. A registry that
// does not answer is a failure of the dependency, not a missing image.
func (o *Operator) checkImage(ctx context.Context, ref string) error {
	if ref == "" || o.d.Images == nil {
		return nil
	}
	found, err := o.d.Images.Exists(ctx, ref)
	var outside *ImageOutsideRegistryError
	switch {
	case errors.As(err, &outside):
		return outside
	case err != nil:
		return dep("images", "exists", err)
	case !found:
		return &ImageMissingError{Image: ref}
	}
	return nil
}

// CredentialsSecret is the Secret of a project that its runs with a stack read: the key of the model for the agent, the
// forge account for the clone and the push.
const CredentialsSecret = "nexus-agent-credentials"

// checkCredentials refuses a run with a stack whose project lacks its credentials: its pod would wait forever for them.
// checkBudget fails a request of a project whose spend of the month has reached a cap, or cannot be read under one.
// A project without a cap, or an operator without both budget ports, is not checked.
func (o *Operator) checkBudget(ctx context.Context, project domain.ProjectID) error {
	if o.d.Budgets == nil || o.d.Spending == nil {
		return nil
	}
	budget, err := o.d.Budgets.Get(ctx, project)
	if err != nil {
		return dep("budgets", "get", err)
	}
	if !budget.HasCap() {
		return nil
	}
	now := o.d.Clock()
	month := domain.MonthOf(now)
	spend, err := o.d.Spending.MonthSpend(ctx, project, month, now)
	if err != nil {
		return &BudgetUnreadableError{Project: project, Err: err}
	}
	reading := budget.Evaluate(spend, month)
	if kind, ok := reading.Exhausted(); ok {
		capped := reading.Tokens
		if kind == domain.CapEuros {
			capped = reading.Euros
		}
		return &BudgetExhaustedError{Project: project, Kind: kind, Spent: capped.Spent, Cap: *capped.Cap}
	}
	// An unpriced model hides part of the euro spend: the euro cap cannot be checked.
	if budget.Caps().Euros != nil && spend.Unpriced > 0 {
		return &BudgetUnreadableError{Project: project, Unpriced: spend.Unpriced}
	}
	return nil
}

func (o *Operator) checkCredentials(ctx context.Context, project domain.ProjectID) error {
	missing, err := o.d.Credentials.Missing(ctx, project)
	if err != nil {
		return dep("credentials", "missing", err)
	}
	if missing = RequiredMissing(missing); len(missing) > 0 {
		if files, ok := o.d.Credentials.(CredentialsDirectory); ok {
			return &CredentialsMissingError{Project: project, Directory: files.Directory(project), Keys: missing}
		}
		return &CredentialsMissingError{Project: project, Secret: CredentialsSecret, Keys: missing}
	}
	return nil
}

// Cancel stops a run: at once when it is queued or starting, after the agent confirms when it is running.
func (o *Operator) Cancel(ctx context.Context, id domain.RunID) (View, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	run, err := o.find(ctx, id)
	if err != nil {
		return View{}, err
	}
	if err := o.cancel(ctx, run, domain.CancelRequested); err != nil {
		return View{}, err
	}
	if run.State().IsTerminal() {
		if err := o.schedule(ctx); err != nil {
			return View{}, err
		}
	}
	return o.view(ctx, run)
}

// cancel records the cancellation of a run with its cause, saves it and carries out its effect. It does not schedule.
func (o *Operator) cancel(ctx context.Context, run *domain.Run, cause domain.CancelCause) error {
	effect, err := run.Cancel(o.d.Clock(), cause)
	if err != nil {
		return err
	}
	if err := o.d.Runs.Save(ctx, run); err != nil {
		return dep("runs", "save", err)
	}
	switch effect {
	case domain.CancelledNow:
		o.release(ctx, run)
	case domain.CancelledNowStopWorkload:
		o.stop(ctx, run)
		o.release(ctx, run)
	case domain.AskAgentToStop:
		o.askAgent(ctx, run)
	}
	o.log.Info("run cancel requested", "run", run.ID(), "project", run.Project(), "state", run.State(), "cause", cause)
	return nil
}

// RunUsage is the token use of a run. BreakdownKnown is false as soon as one call gave only a total.
type RunUsage struct {
	Total, Input, Output, Cache uint64
	BreakdownKnown              bool
	Models                      []domain.ModelUsage // ordered by model, empty for a run without call
}

// Detail is a run with its queue position and its token use.
type Detail struct {
	View
	Usage RunUsage
}

// ListFilter narrows a list of runs; an empty field matches all.
type ListFilter struct {
	Project domain.ProjectID
	State   domain.State
}

// Get reads a run with its queue position and its token use.
func (o *Operator) Get(ctx context.Context, id domain.RunID) (Detail, error) {
	run, err := o.find(ctx, id)
	if err != nil {
		return Detail{}, err
	}
	view, err := o.view(ctx, run)
	if err != nil {
		return Detail{}, err
	}
	rows, err := o.d.Usage.All(ctx)
	if err != nil {
		return Detail{}, dep("usage", "all", err)
	}
	return Detail{View: view, Usage: usageFor(usageOf(rows), id)}, nil
}

// List reads the runs that match the filter, the newest first.
func (o *Operator) List(ctx context.Context, f ListFilter) ([]Detail, error) {
	all, err := o.d.Runs.All(ctx)
	if err != nil {
		return nil, dep("runs", "all", err)
	}
	open, err := o.d.Runs.Open(ctx)
	if err != nil {
		return nil, dep("runs", "open", err)
	}
	rows, err := o.d.Usage.All(ctx)
	if err != nil {
		return nil, dep("usage", "all", err)
	}
	positions, usage := domain.QueuePositions(open), usageOf(rows)
	var out []Detail
	for _, run := range all {
		if (f.Project != "" && run.Project() != f.Project) || (f.State != "" && run.State() != f.State) {
			continue
		}
		view := View{Run: run, QueuePosition: positions[run.ID()]}
		if !run.State().IsTerminal() { // a run that is over no longer has its stack
			view.Warnings = o.warnings(ctx, run)
		}
		out = append(out, Detail{View: view, Usage: usageFor(usage, run.ID())})
	}
	sort.Slice(out, func(i, j int) bool {
		a, b := out[i].Run, out[j].Run
		if !a.RequestedAt().Equal(b.RequestedAt()) {
			return a.RequestedAt().After(b.RequestedAt())
		}
		return a.ID() > b.ID()
	})
	return out, nil
}

// usageFor is the use of a run; one without any call used nothing, and nothing is known.
func usageFor(byRun map[domain.RunID]RunUsage, id domain.RunID) RunUsage {
	if u, ok := byRun[id]; ok {
		return u
	}
	return RunUsage{BreakdownKnown: true, Models: []domain.ModelUsage{}}
}

// usageOf sums the consumption of each run. A run without any call is absent from the map: its zero value has a known
// breakdown, since nothing is unknown.
func usageOf(rows []domain.Consumption) map[domain.RunID]RunUsage {
	out := map[domain.RunID]RunUsage{}
	for _, c := range rows {
		u, seen := out[c.Run]
		if !seen {
			u.BreakdownKnown = true
		}
		u.Total += c.Total
		if c.BreakdownKnown {
			u.Input, u.Output, u.Cache = u.Input+c.Input, u.Output+c.Output, u.Cache+c.Cache
		} else {
			u.BreakdownKnown = false
		}
		out[c.Run] = u
	}
	for run, models := range domain.UsageByModel(rows) {
		u := out[run]
		u.Models = models
		out[run] = u
	}
	return out
}

// Receive applies a message of an emitter of a run, once, and tells what it made of its sequence number. A message already
// received is a replay: acknowledged, not applied. A message ahead of its sequence is a gap: neither applied nor taken, so
// that the emitter sends what is missing or declares it lost. A message about a run that is over is ignored: a lost run
// is not brought back.
//
// The operator redistributes to the control plane of the requests what concerns it. A request, a token report and a state
// file go there before their number is taken: when the control plane does not take them, Receive fails, the message stays
// unacknowledged and its emitter sends it again. That happens without the lock of the operator, so that a slow control
// plane holds no other run back. A step change is not pushed: the control plane follows the flow of events of the operator.
func (o *Operator) Receive(ctx context.Context, id domain.RunID, msg AgentMessage) (Receipt, error) {
	if msg.Seq == 0 && msg.Event != nil {
		msg.Seq = msg.Event.Seq // a step event always carries its number
	}
	if msg.Emitter == "" {
		msg.Emitter = domain.EmitterAgent
	}
	if msg.FirstSeq == 0 {
		msg.FirstSeq = msg.Seq
	}
	if msg.Request != nil || msg.Usage != nil || msg.StateFile != nil {
		project, receipt, err := o.judge(ctx, id, msg)
		if err != nil || receipt.Verdict != domain.Fresh {
			return receipt, err
		}
		if err := o.hand(ctx, project, id, msg); err != nil {
			return receipt, err
		}
	}
	return o.apply(ctx, id, msg)
}

// judge tells what the sequence number of a message says, without applying anything.
func (o *Operator) judge(ctx context.Context, id domain.RunID, msg AgentMessage) (domain.ProjectID, Receipt, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	run, err := o.find(ctx, id)
	if err != nil {
		return "", Receipt{}, err
	}
	verdict := domain.Fresh
	switch {
	case run.State().IsTerminal():
		verdict = domain.Replay
	case msg.Seq > 0:
		verdict = run.JudgeRange(msg.Emitter, msg.FirstSeq, msg.Seq)
	}
	return run.Project(), Receipt{Verdict: verdict, Last: run.LastSeqOf(msg.Emitter)}, nil
}

// hand gives a request, a token report or a state file to the control plane of the requests.
func (o *Operator) hand(ctx context.Context, project domain.ProjectID, id domain.RunID, msg AgentMessage) error {
	switch {
	case msg.Request != nil:
		if o.d.Requests == nil {
			return &PortUnsetError{Port: "requests"}
		}
		if err := o.d.Requests.Deposit(ctx, project, id, *msg.Request); err != nil {
			return dep("requests", "deposit", err)
		}
	case msg.Usage != nil:
		if o.d.Reports == nil {
			return &PortUnsetError{Port: "reports"}
		}
		if err := o.d.Reports.Report(ctx, project, id, *msg.Usage); err != nil {
			return dep("reports", "report", err)
		}
	case msg.StateFile != nil:
		if !msg.StateFile.Valid {
			o.log.Warn("a state file that does not match its digest was dropped", "run", id, "project", project, "execution", msg.StateFile.ExecutionID)
			return nil
		}
		if o.d.States == nil {
			return &PortUnsetError{Port: "states"}
		}
		if err := o.d.States.Put(ctx, project, id, *msg.StateFile); err != nil {
			return dep("states", "put", err)
		}
	}
	return nil
}

// apply applies a message to the run, under the lock of the operator.
func (o *Operator) apply(ctx context.Context, id domain.RunID, msg AgentMessage) (Receipt, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	run, err := o.find(ctx, id)
	if err != nil {
		return Receipt{}, err
	}
	emitter := msg.Emitter
	receipt := func(v domain.Verdict) Receipt { return Receipt{Verdict: v, Last: run.LastSeqOf(emitter)} }
	if run.State().IsTerminal() {
		o.log.Warn("agent message ignored for a finished run", "run", id, "state", run.State())
		delete(o.changes, id)
		return receipt(domain.Replay), nil
	}
	if msg.Seq > 0 {
		if v := run.JudgeRange(emitter, msg.FirstSeq, msg.Seq); v != domain.Fresh {
			return receipt(v), nil
		}
	}
	now := o.d.Clock()
	switch {
	case msg.Lost != nil && msg.Seq > 0 && msg.Origin != "":
		// A collector relays the loss of an emitter of its pod: the range is in the numbers of that emitter, and the
		// declaration holds the number Seq in the sequence of the collector, taken below as for any numbered message.
		if run.RecordRelayedLoss(msg.Origin, msg.Lost.First, msg.Lost.Last) {
			o.log.Warn("messages of a run were lost by an emitter of its pod", "run", id, "project", run.Project(),
				"emitter", msg.Origin, "relayed_by", emitter, "first", msg.Lost.First, "last", msg.Lost.Last, "lost_total", run.LostCount(msg.Origin))
		}
	case msg.Lost != nil:
		if run.DeclareLost(emitter, msg.Lost.First, msg.Lost.Last) {
			o.log.Warn("messages of a run were lost by their emitter", "run", id, "project", run.Project(),
				"emitter", emitter, "first", msg.Lost.First, "last", msg.Lost.Last, "lost_total", run.LostCount(emitter))
		}
	case msg.Hello:
		err = o.hello(ctx, run, emitter, now)
	case msg.Heartbeat:
		err = run.Beat(now)
	case msg.Event != nil:
		if err = run.Beat(now); err == nil {
			o.recordSteps(run, msg)
			err = o.applyEvent(ctx, run, emitter, msg.Seq, *msg.Event, now)
		}
	case msg.Result != nil && run.Workflow() == mergeWorkflow:
		// The push of a merge-change run comes from its push container, never from the agent: the run waits for it.
		err = run.AwaitPush(*msg.Result, now)
	case msg.Result != nil:
		err = run.Finish(*msg.Result, now)
	case msg.PluginAbsent:
		if run.MarkPluginAbsent() {
			o.log.Warn("the dashboard plugin did not start in the pod of this run", "run", run.ID(), "project", run.Project())
		}
	}
	if err != nil {
		return receipt(domain.Fresh), err
	}
	if msg.Seq > 0 && msg.Result == nil {
		run.TakeThrough(emitter, msg.FirstSeq, msg.Seq)
	}
	if err := o.d.Runs.Save(ctx, run); err != nil {
		return Receipt{}, dep("runs", "save", err)
	}
	out := receipt(domain.Fresh)
	if msg.Result != nil && msg.Seq > 0 {
		// The run is over and takes no number any more: the result is acknowledged by its own.
		out.Last = msg.Seq
	}
	if run.State().IsTerminal() {
		o.log.Info("run finished", "run", id, "project", run.Project(), "state", run.State())
		delete(o.changes, id)
		o.release(ctx, run)
		if err := o.schedule(ctx); err != nil {
			return out, err
		}
	}
	return out, nil
}

// hello takes the first message of a flow. The agent, or the collector that speaks for it, starts the run; the plugin
// only shows that it is there.
func (o *Operator) hello(ctx context.Context, run *domain.Run, emitter domain.Emitter, now time.Time) error {
	if emitter == domain.EmitterPlugin {
		if run.State() == domain.Starting {
			return nil
		}
		return run.Beat(now)
	}
	var err error
	if run.State() == domain.Starting {
		err = run.Hello(now)
	} else {
		err = run.Beat(now)
	}
	if err == nil && run.CancelRequested() {
		o.askAgent(ctx, run) // the agent came back after a cancellation: ask again
	}
	return err
}

// applyEvent records the consumption of a step before the run takes the event, so that a failed write leaves the event
// unacknowledged and its emitter sends it again.
func (o *Operator) applyEvent(ctx context.Context, run *domain.Run, emitter domain.Emitter, seq uint64, ev StepEvent, now time.Time) error {
	if ev.Usage != nil {
		if err := o.count(ctx, run, emitter, seq, ev.Step, *ev.Usage, now); err != nil {
			return err
		}
	}
	// Another channel may have reported the same change already: the plugin over HTTP, under the same identity, or the
	// other emitter of the run. Then only the number is taken.
	if ev.Status != "" {
		if o.markSeen(run.ID(), string(run.ID())+"/"+ev.Status+"/"+ev.Step+"/0") || !o.changesOf(run.ID()).New(ev.Step, ev.Status, ev.At) {
			return nil
		}
	}
	return run.SeeStep(ev.Step, ev.At)
}

// recordSteps adds the step changes of a message to the history of the run. Only the agent's count: it reads the state file
// of AWF, so a finished step carries its start and the step of a sub-workflow its prefix, which the plugin gives neither. It
// comes before the deduplication of applyEvent, which drops the agent's event when the plugin reported the change first;
// the history ignores a change it already holds.
func (o *Operator) recordSteps(run *domain.Run, msg AgentMessage) {
	if origin := msg.Origin; origin != domain.EmitterAgent && (origin != "" || msg.Emitter != domain.EmitterAgent) {
		return
	}
	for _, ev := range append(append([]StepEvent(nil), msg.Earlier...), *msg.Event) {
		var outcome domain.StepOutcome
		switch ev.Status {
		case "step.started":
			outcome = run.RecordStep(ev.Step, domain.StepRunning, ev.At, time.Time{})
		case "step.completed":
			outcome = run.RecordStep(ev.Step, domain.StepCompleted, ev.StartedAt, ev.At)
		case "step.failed":
			outcome = run.RecordStep(ev.Step, domain.StepFailed, ev.StartedAt, ev.At)
			run.RecordOutput(ev.Step, ev.Output)
		}
		if outcome == domain.StepDropped {
			o.log.Warn("the history of the steps of a run is full: the next steps are not kept", "run", run.ID(), "project", run.Project(), "max", domain.MaxSteps)
		}
	}
}

func (o *Operator) changesOf(id domain.RunID) *domain.Transitions {
	if o.changes == nil {
		o.changes = map[domain.RunID]*domain.Transitions{}
	}
	if o.changes[id] == nil {
		o.changes[id] = &domain.Transitions{}
	}
	return o.changes[id]
}

// count records a consumption once for its emitter and its number.
func (o *Operator) count(ctx context.Context, run *domain.Run, emitter domain.Emitter, seq uint64, step string, u Usage, now time.Time) error {
	c := domain.NewConsumption(domain.Consumption{
		Run: run.ID(), Project: run.Project(), Emitter: emitter, Seq: seq, Step: step, Provider: u.Provider, Model: u.Model,
		Total: u.Total, Input: u.Input, Output: u.Output, Cache: u.Cache, BreakdownKnown: u.BreakdownKnown, At: now,
	})
	if err := o.d.Usage.Append(ctx, c); err != nil {
		return dep("usage", "append", err)
	}
	return nil
}

// StateFile returns the AWF state file to restore before a run that resumes a suspended one starts awf. The control plane
// of the requests keeps it for the chain of runs that this one belongs to. A run that resumes nothing has no state file:
// the control plane is not asked. An outage of the control plane is not a missing file, so that the emitter tries again
// instead of giving the run up.
func (o *Operator) StateFile(ctx context.Context, id domain.RunID) ([]byte, error) {
	o.mu.Lock()
	run, err := o.find(ctx, id)
	o.mu.Unlock()
	if err != nil {
		return nil, err
	}
	if _, resumes := run.Resume(); !resumes {
		return nil, &StateFileNotFoundError{Run: id}
	}
	if o.d.States == nil {
		return nil, &PortUnsetError{Port: "states"}
	}
	content, err := o.d.States.Get(ctx, run.Project(), run.ID())
	if err != nil {
		var missing *StateFileNotFoundError
		if errors.As(err, &missing) {
			return nil, err
		}
		return nil, dep("states", "get", err)
	}
	return content, nil
}

// Consumption returns the token consumption grouped by project, model and optionally day. It covers the runs that
// ended in any state: what a lost or cancelled run reported stays.
func (o *Operator) Consumption(ctx context.Context, q domain.UsageQuery) ([]domain.Bucket, error) {
	all, err := o.d.Usage.All(ctx)
	if err != nil {
		return nil, dep("usage", "all", err)
	}
	return domain.Aggregate(all, q), nil
}

// DetectLost deals with the runs whose agent has been silent for LostAfterIntervals intervals. The cluster tells how the
// workload ended: a run whose Job succeeded or failed takes that outcome, and any other silent run is lost. With
// Config.CatchUp, a run whose workload ended stays as it is while a catch-up delivers its journal, and is lost when the
// catch-up ends without having delivered a result. It frees their
// slots and lets the queue move on. It returns the lost runs. A run whose workload cannot be observed stays as it is
// until the next pass.
func (o *Operator) DetectLost(ctx context.Context) ([]domain.RunID, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	open, err := o.d.Runs.Open(ctx)
	if err != nil {
		return nil, dep("runs", "open", err)
	}
	limit := time.Duration(o.cfg.LostAfterIntervals) * o.cfg.HeartbeatInterval
	now := o.d.Clock()
	var lost []domain.RunID
	var failures []error
	freed := false
	for _, run := range open {
		silence := now.Sub(run.LastBeat())
		held, holds := run.HeldOutcome()
		if !run.State().IsActive() || (!holds && silence <= limit) {
			continue
		}
		workload := Workload{Phase: WorkloadActive}
		if o.d.Workloads != nil {
			observed, err := o.d.Workloads.Observe(ctx, run.Project(), run.ID())
			if err != nil {
				failures = append(failures, dep("workloads", "observe", err))
				continue
			}
			workload = observed
		}
		if workload.Phase == WorkloadStarting {
			continue
		}
		if holds {
			// The agent gave its result: only the report of the push container is missing, whatever the silence.
			if workload.Phase == WorkloadActive {
				continue
			}
			held.Push = workload.Push
			if held.Push == nil {
				held.Push = &domain.Push{Status: domain.PushFailed, Message: "the push container sent no report"}
			}
			if err := run.Finish(held, now); err != nil {
				return lost, err
			}
			if err := o.d.Runs.Save(ctx, run); err != nil {
				return lost, dep("runs", "save", err)
			}
			o.log.Info("run finished with the report of its push container", "run", run.ID(), "project", run.Project(), "state", run.State())
			o.release(ctx, run)
			freed = true
			continue
		}
		// The silence counts from the start of the agent at the earliest: a long pull of its image leaves the last beat
		// older than the limit when the agent starts.
		if workload.Phase == WorkloadActive && now.Sub(workload.Since) <= limit {
			continue
		}
		before := run.State()
		// A workload that failed before awf ran (workload.Cause) left nothing in the journal: no catch-up.
		if o.cfg.CatchUp && workload.Phase != WorkloadActive && workload.Cause == nil {
			// The pod is over, so the journal has no reader left: the catch-up may read it.
			switch workload.CatchUp {
			case WorkloadActive:
				continue
			case WorkloadSucceeded, WorkloadFailed:
				// It ended and the run is still open: the journal held no result, or could not be delivered in time.
				workload.Phase = WorkloadGone
			default:
				if err := o.d.Executor.CatchUp(ctx, run.Project(), run.ID()); err != nil {
					failures = append(failures, dep("executor", "catch-up", err))
					continue
				}
				o.log.Warn("catch-up started for a run whose workload ended without an acknowledged result", "run", run.ID(), "project", run.Project(), "workload", workload.Phase)
				continue
			}
		}
		switch workload.Phase {
		case WorkloadSucceeded, WorkloadFailed:
			outcome := domain.Outcome{}
			if workload.Phase == WorkloadFailed {
				outcome = domain.Outcome{ExitCode: workload.ExitCode, Cause: workload.Cause}
			}
			if err := run.Finish(outcome, now); err != nil {
				return lost, err
			}
		default:
			if err := run.MarkLost(now); err != nil {
				return lost, err
			}
		}
		if err := o.d.Runs.Save(ctx, run); err != nil {
			return lost, dep("runs", "save", err)
		}
		if run.State() == domain.Lost {
			if workload.Phase == WorkloadActive {
				o.stop(ctx, run)
			}
			o.log.Warn("run lost", "run", run.ID(), "project", run.Project(), "was", before, "silence", silence.String(), "workload", workload.Phase)
			lost = append(lost, run.ID())
		} else {
			o.log.Warn("run finished from its workload after its agent fell silent", "run", run.ID(), "project", run.Project(), "state", run.State(), "silence", silence.String())
		}
		o.release(ctx, run)
		freed = true
	}
	sort.Slice(lost, func(i, j int) bool { return lost[i] < lost[j] })
	if freed {
		if err := o.schedule(ctx); err != nil {
			failures = append(failures, err)
		}
	}
	return lost, errors.Join(failures...)
}

// journalMaxAge is the longest a catch-up may take: past it, a journal that no open run claims is an orphan.
// ponytail: fixed, the maximum of the design (24 h), like the deadline of the catch-up workload.
const journalMaxAge = 24 * time.Hour

// DiscardOrphans removes the journals older than journalMaxAge whose run is over or unknown: what a failed removal or
// an interrupted operator left behind. A journal that cannot be removed does not stop the others. It returns the runs
// whose journal it removed.
func (o *Operator) DiscardOrphans(ctx context.Context) ([]domain.RunID, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	journals, err := o.d.Executor.Journals(ctx)
	if err != nil {
		return nil, dep("executor", "journals", err)
	}
	now := o.d.Clock()
	var discarded []domain.RunID
	var failures []error
	for _, j := range journals {
		if now.Sub(j.CreatedAt) <= journalMaxAge {
			continue
		}
		run, known, err := o.d.Runs.Find(ctx, j.Run)
		if err != nil {
			failures = append(failures, dep("runs", "find", err))
			continue
		}
		if known && !run.State().IsTerminal() {
			continue
		}
		if err := o.d.Executor.Discard(ctx, j.Project, j.Run); err != nil {
			failures = append(failures, dep("executor", "discard", err))
			continue
		}
		o.log.Warn("orphan journal discarded", "run", j.Run, "project", j.Project, "age", now.Sub(j.CreatedAt).String())
		discarded = append(discarded, j.Run)
	}
	return discarded, errors.Join(failures...)
}

// RejectInvalid marks failed the stored runs the repository left out, so that their author sees why they never move. A
// resource that cannot be marked does not stop the others; the error joins the failures and the next pass retries.
func (o *Operator) RejectInvalid(ctx context.Context) ([]Rejection, error) {
	if o.d.Rejections == nil {
		return nil, nil
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	pending, err := o.d.Rejections.Pending(ctx)
	if err != nil {
		return nil, dep("rejections", "pending", err)
	}
	var done []Rejection
	var failures []error
	for _, r := range pending {
		if err := o.d.Rejections.Fail(ctx, r, o.d.Clock()); err != nil {
			failures = append(failures, dep("rejections", "fail", err))
			continue
		}
		o.log.Warn("run marked failed because its resource contradicts the run model", "run", r.Run, "project", r.Project, "field", r.Field)
		done = append(done, r)
	}
	return done, errors.Join(failures...)
}

// Schedule starts the queued runs that a free slot allows. It runs after every change that frees a slot, and on a timer
// so that a restart of the operator resumes the queue.
func (o *Operator) Schedule(ctx context.Context) error {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.schedule(ctx)
}

func (o *Operator) schedule(ctx context.Context) error {
	for {
		open, err := o.d.Runs.Open(ctx)
		if err != nil {
			return dep("runs", "open", err)
		}
		plan := domain.Plan(open, o.cfg.Limits)
		if len(plan) == 0 {
			return nil
		}
		byID := make(map[domain.RunID]*domain.Run, len(open))
		for _, run := range open {
			byID[run.ID()] = run
		}
		for _, id := range plan {
			if err := o.start(ctx, byID[id]); err != nil {
				return err
			}
		}
	}
}

func startSpec(run *domain.Run, inputs domain.Inputs, stack *StackRecord) StartSpec {
	spec := StartSpec{Run: run.ID(), Project: run.Project(), Workflow: run.Workflow(), Inputs: inputs, Resume: resumeOf(run)}
	if stack != nil {
		spec.Environment, spec.Repository, spec.Image = &stack.Environment, &stack.Repository, stack.Image
	}
	return spec
}

// start gives a slot to a queued run and creates its workload. A vault that cannot answer leaves the run queued for the
// next pass. Inputs that are gone, or a workload that cannot be created, fail the run.
func (o *Operator) start(ctx context.Context, run *domain.Run) error {
	inputs, err := o.d.Vault.Get(ctx, run.Project(), run.ID())
	var gone *InputsNotFoundError
	if err != nil && !errors.As(err, &gone) {
		return dep("vault", "get", err)
	}
	var stack *StackRecord
	if o.d.Stacks != nil {
		record, serr := o.d.Stacks.Get(ctx, run.Project(), run.ID())
		var none *StackNotFoundError
		switch {
		case serr == nil:
			stack = &record
		case !errors.As(serr, &none):
			return dep("stacks", "get", serr)
		}
	}
	now := o.d.Clock()
	if err := run.Admit(now); err != nil {
		return err
	}
	spec := startSpec(run, inputs, stack)
	if err == nil && o.d.Reserver != nil {
		o.reserve(run, spec)
	}
	if err := o.d.Runs.Save(ctx, run); err != nil {
		return dep("runs", "save", err)
	}
	if err == nil {
		err = o.d.Executor.Start(ctx, spec)
	}
	if err != nil {
		o.log.Warn("workload could not start", "run", run.ID(), "project", run.Project(), "cause", err.Error())
		if ferr := run.FailToStart(now); ferr != nil {
			return ferr
		}
		o.release(ctx, run)
		if serr := o.d.Runs.Save(ctx, run); serr != nil {
			return dep("runs", "save", serr)
		}
		return nil
	}
	o.log.Info("run starting", "run", run.ID(), "project", run.Project())
	return nil
}

// reserve records what the workload of a starting run reserves. A reservation that cannot be computed or recorded is
// logged and the run starts without one: its cost then counts no reserved share.
func (o *Operator) reserve(run *domain.Run, spec StartSpec) {
	res, err := o.d.Reserver.Reservation(spec)
	if err == nil {
		err = run.Reserve(res)
	}
	if err != nil {
		o.log.Warn("reservation not computed", "run", run.ID(), "project", run.Project(), "cause", err.Error())
	}
}

func resumeOf(run *domain.Run) *domain.Resume {
	if r, ok := run.Resume(); ok {
		return &r
	}
	return nil
}

func (o *Operator) find(ctx context.Context, id domain.RunID) (*domain.Run, error) {
	run, ok, err := o.d.Runs.Find(ctx, id)
	if err != nil {
		return nil, dep("runs", "find", err)
	}
	if !ok {
		return nil, &RunNotFoundError{Run: id}
	}
	return run, nil
}

func (o *Operator) view(ctx context.Context, run *domain.Run) (View, error) {
	open, err := o.d.Runs.Open(ctx)
	if err != nil {
		return View{}, dep("runs", "open", err)
	}
	return View{Run: run, QueuePosition: domain.QueuePositions(open)[run.ID()], Warnings: o.warnings(ctx, run)}, nil
}

// warnings are what the pod does not carry of the stack of the run, read in its record; none without a record. A record
// that cannot be read is logged: the run is served without its warnings.
func (o *Operator) warnings(ctx context.Context, run *domain.Run) []domain.Warning {
	if o.d.Stacks == nil {
		return nil
	}
	record, err := o.d.Stacks.Get(ctx, run.Project(), run.ID())
	var none *StackNotFoundError
	switch {
	case err == nil:
		return record.Environment.Warnings
	case !errors.As(err, &none):
		o.log.Warn("the stack of a run could not be read", "run", run.ID(), "cause", err.Error())
	}
	return nil
}

// release drops the input values, the stack and the journal of a run that is over. A failure is logged: the run's state does not
// depend on it.
func (o *Operator) release(ctx context.Context, run *domain.Run) {
	if err := o.d.Vault.Delete(ctx, run.Project(), run.ID()); err != nil {
		o.log.Warn("inputs could not be deleted", "run", run.ID(), "cause", err.Error())
	}
	if o.d.Stacks != nil {
		if err := o.d.Stacks.Delete(ctx, run.Project(), run.ID()); err != nil {
			o.log.Warn("stack could not be deleted", "run", run.ID(), "cause", err.Error())
		}
	}
	if err := o.d.Executor.Discard(ctx, run.Project(), run.ID()); err != nil {
		o.log.Warn("journal could not be discarded", "run", run.ID(), "cause", err.Error())
	}
}

func (o *Operator) stop(ctx context.Context, run *domain.Run) {
	if err := o.d.Executor.Stop(ctx, run.ID()); err != nil {
		o.log.Warn("workload could not be stopped", "run", run.ID(), "cause", err.Error())
	}
}

func (o *Operator) askAgent(ctx context.Context, run *domain.Run) {
	if err := o.d.Channel.Cancel(ctx, run.ID()); err != nil {
		// The cancellation stays recorded on the run: it is sent again when the agent reconnects.
		o.log.Warn("cancellation could not reach the agent", "run", run.ID(), "cause", err.Error())
	}
}
