// Package portcontract holds the contract cases of the ports that an engine of the operator provides: RunRepository,
// InputVault, Projects and Executor. The kubernetes engine and the docker engine run the same cases from their own tests,
// each with fresh adapters:
//
//	for _, c := range portcontract.Cases() {
//		t.Run(c.Name, func(t *testing.T) { c.Run(t, newSubject(t)) })
//	}
package portcontract

import (
	"context"
	"errors"
	"reflect"
	"slices"
	"time"

	"github.com/gplanchat/susan/internal/operator/application"
	"github.com/gplanchat/susan/internal/operator/domain"
)

// Reporter is the part of *testing.T the cases use. Fatalf must stop the case, as testing.T does.
type Reporter interface {
	Helper()
	Errorf(format string, args ...any)
	Fatalf(format string, args ...any)
}

// Subject is an engine under test: its adapters, fresh for each case, and what a case needs to observe them.
type Subject struct {
	Runs     application.RunRepository
	Vault    application.InputVault
	Projects application.Projects
	Executor application.Executor
	// Served is a project the engine serves; Unserved is one it does not.
	Served, Unserved domain.ProjectID
	// Workload tells whether the engine holds a workload for the run (a Job, a container).
	Workload func(r Reporter, project domain.ProjectID, id domain.RunID) bool
}

// Port names the port a case checks. An adapter that provides some of the ports runs the cases of those only.
type Port string

const (
	Runs     Port = "runs"
	Vault    Port = "vault"
	Projects Port = "projects"
	Executor Port = "executor"
)

// Case is one behaviour of the contract. Negative is set for a case that an adapter which keeps nothing passes by
// construction: it checks that an absence is not an error.
type Case struct {
	Name     string
	Port     Port
	Negative bool
	Run      func(r Reporter, s Subject)
}

// CasesFor returns the cases of the given ports, in the order of Cases.
func CasesFor(ports ...Port) []Case {
	var out []Case
	for _, c := range Cases() {
		if slices.Contains(ports, c.Port) {
			out = append(out, c)
		}
	}
	return out
}

// at is the time of the runs of the cases, to the second: every store keeps at least that.
var at = time.Date(2026, 11, 14, 9, 30, 0, 0, time.UTC)

func restore(r Reporter, s domain.Snapshot) *domain.Run {
	r.Helper()
	run, err := domain.Restore(s)
	if err != nil {
		r.Fatalf("the case builds an invalid run: %v", err)
	}
	return run
}

// runningRun is a run in progress that heard from three emitters and recorded a loss.
func runningRun(r Reporter, project domain.ProjectID, id domain.RunID) *domain.Run {
	r.Helper()
	return restore(r, domain.Snapshot{
		ID: id, Project: project, Workflow: "factory/ask", InputNames: []string{"change"}, State: domain.Running,
		RequestedAt: at, StartedAt: at.Add(time.Second), LastBeat: at.Add(time.Minute), CurrentStep: "check", StepAt: at.Add(time.Minute),
		LastSeq: 9, Seqs: map[domain.Emitter]uint64{domain.EmitterAgent: 9, domain.EmitterPlugin: 4, domain.EmitterCollector: 7},
		Lost:      []domain.Loss{{Emitter: domain.EmitterPlugin, First: 1, Last: 2}},
		LostCount: map[domain.Emitter]uint64{domain.EmitterPlugin: 2},
		Steps: []domain.StepSpan{
			{Name: "plan", Status: domain.StepCompleted, StartedAt: at.Add(2 * time.Second), FinishedAt: at.Add(20 * time.Second)},
			{Name: "check/lint", Status: domain.StepFailed, StartedAt: at.Add(21 * time.Second), FinishedAt: at.Add(30 * time.Second)},
			{Name: "check", Status: domain.StepRunning, StartedAt: at.Add(31 * time.Second)},
		},
	})
}

func queuedRun(r Reporter, project domain.ProjectID, id domain.RunID) *domain.Run {
	r.Helper()
	return restore(r, domain.Snapshot{ID: id, Project: project, Workflow: "factory/ask", State: domain.Queued, RequestedAt: at})
}

func completedRun(r Reporter, project domain.ProjectID, id domain.RunID) *domain.Run {
	r.Helper()
	code := 0
	return restore(r, domain.Snapshot{
		ID: id, Project: project, Workflow: "factory/ask", State: domain.Completed, ExitCode: &code,
		RequestedAt: at, StartedAt: at.Add(time.Second), LastBeat: at.Add(time.Minute), FinishedAt: at.Add(2 * time.Minute),
	})
}

func save(r Reporter, s Subject, run *domain.Run) {
	r.Helper()
	if err := s.Runs.Save(context.Background(), run); err != nil {
		r.Fatalf("Save(%s) = %v", run.ID(), err)
	}
}

func find(r Reporter, s Subject, id domain.RunID) *domain.Run {
	r.Helper()
	run, ok, err := s.Runs.Find(context.Background(), id)
	if err != nil || !ok {
		r.Fatalf("Find(%s) = %v, %v ; the run was saved", id, ok, err)
	}
	return run
}

func ids(runs []*domain.Run) []domain.RunID {
	out := []domain.RunID{}
	for _, run := range runs {
		out = append(out, run.ID())
	}
	slices.Sort(out)
	return out
}

// sameTime compares two times to the second, in any zone: a store may drop the monotonic clock and the zone.
func sameTime(a, b time.Time) bool { return a.Truncate(time.Second).Equal(b.Truncate(time.Second)) }

// Cases returns the contract of the ports of an engine.
func Cases() []Case {
	return []Case{
		{Name: "a saved run is found as it was saved, with the sequence of each emitter and its losses", Port: Runs, Run: func(r Reporter, s Subject) {
			want := runningRun(r, s.Served, "run-1").Snapshot()
			save(r, s, runningRun(r, s.Served, "run-1"))
			got := find(r, s, "run-1").Snapshot()
			if got.ID != want.ID || got.Project != want.Project || got.Workflow != want.Workflow || got.State != want.State || got.CurrentStep != want.CurrentStep {
				r.Errorf("run read back: %+v, want %+v", got, want)
			}
			if !reflect.DeepEqual(got.InputNames, want.InputNames) {
				r.Errorf("input names read back: %v, want %v", got.InputNames, want.InputNames)
			}
			if got.LastSeq != want.LastSeq || !reflect.DeepEqual(got.Seqs, want.Seqs) {
				r.Errorf("sequences read back: %d %v, want %d %v ; without them a restart applies a replay twice", got.LastSeq, got.Seqs, want.LastSeq, want.Seqs)
			}
			if !reflect.DeepEqual(got.Lost, want.Lost) || !reflect.DeepEqual(got.LostCount, want.LostCount) {
				r.Errorf("losses read back: %v %v, want %v %v", got.Lost, got.LostCount, want.Lost, want.LostCount)
			}
			if len(got.Steps) != len(want.Steps) {
				r.Errorf("steps read back: %+v, want %+v", got.Steps, want.Steps)
			}
			for i := range min(len(got.Steps), len(want.Steps)) {
				g, w := got.Steps[i], want.Steps[i]
				if g.Name != w.Name || g.Status != w.Status || !sameTime(g.StartedAt, w.StartedAt) || !sameTime(g.FinishedAt, w.FinishedAt) || g.FinishedAt.IsZero() != w.FinishedAt.IsZero() {
					r.Errorf("step %d read back: %+v, want %+v", i, g, w)
				}
			}
			for name, pair := range map[string][2]time.Time{
				"requested": {got.RequestedAt, want.RequestedAt}, "started": {got.StartedAt, want.StartedAt},
				"last beat": {got.LastBeat, want.LastBeat}, "step": {got.StepAt, want.StepAt},
			} {
				if !sameTime(pair[0], pair[1]) {
					r.Errorf("%s at %v, want %v", name, pair[0], pair[1])
				}
			}
		}},
		{Name: "a second save replaces the state of the run", Port: Runs, Run: func(r Reporter, s Subject) {
			save(r, s, queuedRun(r, s.Served, "run-1"))
			save(r, s, runningRun(r, s.Served, "run-1"))
			if got := find(r, s, "run-1"); got.State() != domain.Running || got.LastSeqOf(domain.EmitterPlugin) != 4 {
				r.Errorf("after the second save: state %s, plugin at %d", got.State(), got.LastSeqOf(domain.EmitterPlugin))
			}
			all, err := s.Runs.All(context.Background())
			if err != nil || len(all) != 1 {
				r.Errorf("All = %v, %v ; want the one run", ids(all), err)
			}
		}},
		{Name: "a finished run keeps its exit code", Port: Runs, Run: func(r Reporter, s Subject) {
			save(r, s, completedRun(r, s.Served, "run-1"))
			got := find(r, s, "run-1").Snapshot()
			if got.State != domain.Completed || got.ExitCode == nil || *got.ExitCode != 0 || !sameTime(got.FinishedAt, at.Add(2*time.Minute)) {
				r.Errorf("finished run read back: state %s, exit %v, finished %v", got.State, got.ExitCode, got.FinishedAt)
			}
		}},
		{Name: "an unknown run is not found, without an error", Port: Runs, Negative: true, Run: func(r Reporter, s Subject) {
			if run, ok, err := s.Runs.Find(context.Background(), "absent"); err != nil || ok || run != nil {
				r.Errorf("Find(absent) = %v, %v, %v", run, ok, err)
			}
		}},
		{Name: "the open runs leave out the finished ones, and all the runs hold both", Port: Runs, Run: func(r Reporter, s Subject) {
			save(r, s, queuedRun(r, s.Served, "run-open"))
			save(r, s, runningRun(r, s.Served, "run-running"))
			save(r, s, completedRun(r, s.Served, "run-done"))
			open, err := s.Runs.Open(context.Background())
			if err != nil || !slices.Equal(ids(open), []domain.RunID{"run-open", "run-running"}) {
				r.Errorf("Open = %v, %v", ids(open), err)
			}
			all, err := s.Runs.All(context.Background())
			if err != nil || !slices.Equal(ids(all), []domain.RunID{"run-done", "run-open", "run-running"}) {
				r.Errorf("All = %v, %v", ids(all), err)
			}
		}},
		{Name: "the vault gives back the inputs it keeps", Port: Vault, Run: func(r Reporter, s Subject) {
			in := domain.NewInputs(map[string]string{"change": "add-login", "prompt": "ligne 1\nligne 2\n"})
			if err := s.Vault.Put(context.Background(), s.Served, "run-1", in); err != nil {
				r.Fatalf("Put = %v", err)
			}
			got, err := s.Vault.Get(context.Background(), s.Served, "run-1")
			if err != nil || !slices.Equal(got.Names(), in.Names()) {
				r.Fatalf("Get = %v, %v", got.Names(), err)
			}
			for _, name := range in.Names() {
				want, _ := in.Value(name)
				if value, ok := got.Value(name); !ok || value != want {
					r.Errorf("input %s read back with another value", name)
				}
			}
		}},
		{Name: "the vault tells that it holds nothing for a run", Port: Vault, Run: func(r Reporter, s Subject) {
			_, err := s.Vault.Get(context.Background(), s.Served, "absent")
			var missing *application.InputsNotFoundError
			if !errors.As(err, &missing) {
				r.Errorf("Get(absent) = %v, want an InputsNotFoundError", err)
			}
		}},
		{Name: "the vault forgets the inputs it deletes, and deleting nothing is not an error", Port: Vault, Run: func(r Reporter, s Subject) {
			if err := s.Vault.Put(context.Background(), s.Served, "run-1", domain.NewInputs(map[string]string{"change": "x"})); err != nil {
				r.Fatalf("Put = %v", err)
			}
			for range 2 {
				if err := s.Vault.Delete(context.Background(), s.Served, "run-1"); err != nil {
					r.Fatalf("Delete = %v", err)
				}
			}
			var missing *application.InputsNotFoundError
			if _, err := s.Vault.Get(context.Background(), s.Served, "run-1"); !errors.As(err, &missing) {
				r.Errorf("Get after Delete = %v, want an InputsNotFoundError", err)
			}
		}},
		{Name: "a served project is known, another one is not", Port: Projects, Run: func(r Reporter, s Subject) {
			if known, err := s.Projects.Known(context.Background(), s.Served); err != nil || !known {
				r.Errorf("Known(%s) = %v, %v", s.Served, known, err)
			}
			if known, err := s.Projects.Known(context.Background(), s.Unserved); err != nil || known {
				r.Errorf("Known(%s) = %v, %v", s.Unserved, known, err)
			}
		}},
		{Name: "the executor starts a workload once, and stops it", Port: Executor, Run: func(r Reporter, s Subject) {
			save(r, s, queuedRun(r, s.Served, "run-1"))
			spec := application.StartSpec{Run: "run-1", Project: s.Served, Workflow: "factory/ask", Inputs: domain.NewInputs(map[string]string{"change": "x"})}
			for range 2 {
				if err := s.Executor.Start(context.Background(), spec); err != nil {
					r.Fatalf("Start = %v ; starting twice is not an error", err)
				}
			}
			if !s.Workload(r, s.Served, "run-1") {
				r.Fatalf("no workload after Start")
			}
			if err := s.Executor.Stop(context.Background(), "run-1"); err != nil {
				r.Fatalf("Stop = %v", err)
			}
			if s.Workload(r, s.Served, "run-1") {
				r.Errorf("the workload is still there after Stop")
			}
		}},
		{Name: "stopping or discarding a run without a workload is not an error", Port: Executor, Negative: true, Run: func(r Reporter, s Subject) {
			if err := s.Executor.Stop(context.Background(), "absent"); err != nil {
				r.Errorf("Stop(absent) = %v", err)
			}
			if err := s.Executor.Discard(context.Background(), s.Served, "absent"); err != nil {
				r.Errorf("Discard(absent) = %v", err)
			}
		}},
	}
}
