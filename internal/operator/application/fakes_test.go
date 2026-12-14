package application_test

import (
	"context"
	"fmt"
	"slices"
	"sync"
	"time"

	"github.com/gplanchat/susan/internal/operator/application"
	"github.com/gplanchat/susan/internal/operator/domain"
)

type memRepo struct {
	mu    sync.Mutex
	runs  map[domain.RunID]*domain.Run
	fail  error
	finds int // reads of a run, to tell an event that was dropped before reading from one that was applied
}

func newRepo() *memRepo { return &memRepo{runs: map[domain.RunID]*domain.Run{}} }

func (r *memRepo) Find(_ context.Context, id domain.RunID) (*domain.Run, bool, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.finds++
	run, ok := r.runs[id]
	return run, ok, r.fail
}
func (r *memRepo) readCount() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.finds
}
func (r *memRepo) Save(_ context.Context, run *domain.Run) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.fail != nil {
		return r.fail
	}
	r.runs[run.ID()] = run
	return nil
}
func (r *memRepo) All(context.Context) ([]*domain.Run, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []*domain.Run
	for _, run := range r.runs {
		out = append(out, run)
	}
	return out, r.fail
}
func (r *memRepo) Open(context.Context) ([]*domain.Run, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []*domain.Run
	for _, run := range r.runs {
		if !run.State().IsTerminal() {
			out = append(out, run)
		}
	}
	return out, r.fail
}

func (r *memRepo) OfProject(_ context.Context, project domain.ProjectID) ([]*domain.Run, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []*domain.Run
	for _, run := range r.runs {
		if run.Project() == project {
			out = append(out, run)
		}
	}
	return out, r.fail
}

type fakeProjects map[domain.ProjectID]bool

func (p fakeProjects) Known(_ context.Context, id domain.ProjectID) (bool, error) { return p[id], nil }

type fakeExecutor struct {
	mu          sync.Mutex
	started     []application.StartSpec
	stopped     []domain.RunID
	discarded   []domain.RunID
	caughtUp    []domain.RunID
	catchUpErr  error
	journals    []application.Journal
	journalsErr error
	failOn      map[domain.RunID]error
}

func (e *fakeExecutor) Start(_ context.Context, spec application.StartSpec) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if err := e.failOn[spec.Run]; err != nil {
		return err
	}
	e.started = append(e.started, spec)
	return nil
}
func (e *fakeExecutor) Stop(_ context.Context, id domain.RunID) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.stopped = append(e.stopped, id)
	return nil
}
func (e *fakeExecutor) Discard(_ context.Context, _ domain.ProjectID, id domain.RunID) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.discarded = append(e.discarded, id)
	return nil
}
func (e *fakeExecutor) CatchUp(_ context.Context, _ domain.ProjectID, id domain.RunID) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.catchUpErr != nil {
		return e.catchUpErr
	}
	e.caughtUp = append(e.caughtUp, id)
	return nil
}
func (e *fakeExecutor) Journals(context.Context) ([]application.Journal, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.journals, e.journalsErr
}
func (e *fakeExecutor) startedIDs() (out []domain.RunID) {
	e.mu.Lock()
	defer e.mu.Unlock()
	for _, s := range e.started {
		out = append(out, s.Run)
	}
	return out
}

type memVault struct {
	mu     sync.Mutex
	stored map[domain.RunID]domain.Inputs
	ops    []string // "put p run-1": the call and the project it was addressed to
	getErr error    // what Get answers instead of the inputs, when set
	putErr error    // what Put answers instead of storing, when set
}

func newVault() *memVault { return &memVault{stored: map[domain.RunID]domain.Inputs{}} }
func (v *memVault) Put(_ context.Context, project domain.ProjectID, id domain.RunID, in domain.Inputs) error {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.ops = append(v.ops, "put "+string(project)+" "+string(id))
	if v.putErr != nil {
		return v.putErr
	}
	v.stored[id] = in
	return nil
}
func (v *memVault) Get(_ context.Context, project domain.ProjectID, id domain.RunID) (domain.Inputs, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.ops = append(v.ops, "get "+string(project)+" "+string(id))
	if v.getErr != nil {
		return domain.Inputs{}, v.getErr
	}
	in, ok := v.stored[id]
	if !ok {
		return domain.Inputs{}, &application.InputsNotFoundError{Run: id}
	}
	return in, nil
}
func (v *memVault) Delete(_ context.Context, project domain.ProjectID, id domain.RunID) error {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.ops = append(v.ops, "delete "+string(project)+" "+string(id))
	delete(v.stored, id)
	return nil
}
func (v *memVault) has(id domain.RunID) bool {
	v.mu.Lock()
	defer v.mu.Unlock()
	_, ok := v.stored[id]
	return ok
}

type fakeChannel struct {
	mu        sync.Mutex
	cancelled []domain.RunID
}

func (c *fakeChannel) Cancel(_ context.Context, id domain.RunID) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.cancelled = append(c.cancelled, id)
	return nil
}

type seqIDs struct{ n int }

func (s *seqIDs) New() domain.RunID { s.n++; return domain.RunID(fmt.Sprintf("r%d", s.n)) }

type clock struct{ now time.Time }

func (c *clock) Now() time.Time          { return c.now }
func (c *clock) advance(d time.Duration) { c.now = c.now.Add(d) }

type memUsage struct {
	mu   sync.Mutex
	rows []domain.Consumption
	fail error
}

func (u *memUsage) Append(_ context.Context, c domain.Consumption) error {
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.fail != nil {
		return u.fail
	}
	for _, r := range u.rows {
		if r.Run == c.Run && r.Emitter == c.Emitter && r.Seq == c.Seq {
			return nil
		}
	}
	u.rows = append(u.rows, c)
	return nil
}
func (u *memUsage) All(context.Context) ([]domain.Consumption, error) {
	u.mu.Lock()
	defer u.mu.Unlock()
	return append([]domain.Consumption(nil), u.rows...), nil
}
func (u *memUsage) Between(_ context.Context, project domain.ProjectID, runs []domain.RunID, from, to time.Time) ([]domain.Consumption, error) {
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.fail != nil {
		return nil, u.fail
	}
	var out []domain.Consumption
	for _, c := range u.rows {
		if c.Project == project && slices.Contains(runs, c.Run) && !c.At.Before(from) && c.At.Before(to) {
			out = append(out, c)
		}
	}
	return out, nil
}

// memRejections holds the resources a repository left out, until Fail marks them.
type memRejections struct {
	mu         sync.Mutex
	pending    []application.Rejection
	failed     []application.Rejection
	failedAt   []time.Time
	pendingErr error
	failOn     map[domain.RunID]error
}

func (m *memRejections) Pending(context.Context) ([]application.Rejection, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]application.Rejection(nil), m.pending...), m.pendingErr
}

func (m *memRejections) Fail(_ context.Context, r application.Rejection, at time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.failOn[r.Run]; err != nil {
		return err
	}
	m.failed = append(m.failed, r)
	m.failedAt = append(m.failedAt, at)
	for i, p := range m.pending {
		if p.Run == r.Run {
			m.pending = append(m.pending[:i], m.pending[i+1:]...)
			break
		}
	}
	return nil
}

// copyingRepo hands out copies, as a repository over a database or the cluster does: a change to a returned run reaches
// the store only through Save.
type copyingRepo struct{ inner *memRepo }

func copyOf(run *domain.Run) *domain.Run {
	if run == nil {
		return nil
	}
	copied, err := domain.Restore(run.Snapshot())
	if err != nil {
		panic(err)
	}
	return copied
}

func (r *copyingRepo) Find(ctx context.Context, id domain.RunID) (*domain.Run, bool, error) {
	run, ok, err := r.inner.Find(ctx, id)
	return copyOf(run), ok, err
}
func (r *copyingRepo) Save(ctx context.Context, run *domain.Run) error {
	return r.inner.Save(ctx, copyOf(run))
}
func (r *copyingRepo) All(ctx context.Context) ([]*domain.Run, error) {
	all, err := r.inner.All(ctx)
	for i := range all {
		all[i] = copyOf(all[i])
	}
	return all, err
}
func (r *copyingRepo) Open(ctx context.Context) ([]*domain.Run, error) {
	open, err := r.inner.Open(ctx)
	for i := range open {
		open[i] = copyOf(open[i])
	}
	return open, err
}

func (r *copyingRepo) OfProject(ctx context.Context, project domain.ProjectID) ([]*domain.Run, error) {
	runs, err := r.inner.OfProject(ctx, project)
	for i := range runs {
		runs[i] = copyOf(runs[i])
	}
	return runs, err
}

// fakeWorkloads answers what the cluster says about the workload of a run.
type fakeWorkloads struct {
	mu     sync.Mutex
	answer map[domain.RunID]application.Workload
	err    map[domain.RunID]error
	asked  []domain.RunID
}

func newWorkloads() *fakeWorkloads {
	return &fakeWorkloads{answer: map[domain.RunID]application.Workload{}, err: map[domain.RunID]error{}}
}

func (w *fakeWorkloads) Observe(_ context.Context, _ domain.ProjectID, id domain.RunID) (application.Workload, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.asked = append(w.asked, id)
	if err := w.err[id]; err != nil {
		return application.Workload{}, err
	}
	return w.answer[id], nil
}
