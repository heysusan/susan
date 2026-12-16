package application_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/gplanchat/susan/internal/operator/application"
	"github.com/gplanchat/susan/internal/operator/domain"
)

// rigWithWorkloads is a rig whose operator also asks the cluster about the workload of a silent run.
func rigWithWorkloads(global, perProject int) *rig {
	r := newRig(global, perProject)
	r.op = application.New(application.Config{
		Limits: domain.Limits{Global: global, DefaultPerProject: perProject}, HeartbeatInterval: 10 * time.Second, LostAfterIntervals: 3,
	}, application.Deps{Runs: r.repo, Projects: fakeProjects{"p": true, "q": true}, Executor: r.exec, Vault: r.vault, Usage: r.usage,
		Channel: r.channel, Rejections: r.rejects, Workloads: r.workload, IDs: &seqIDs{}, Clock: r.clock.Now})
	return r
}

func (r *rig) silentRun(t *testing.T, project string) domain.RunID {
	t.Helper()
	id := r.request(t, project).Run.ID()
	r.hello(t, id)
	r.clock.advance(31 * time.Second)
	return id
}

func TestASilentRunWhoseJobFailedTakesTheExitCodeOfTheJob(t *testing.T) {
	r := rigWithWorkloads(5, 5)
	id := r.silentRun(t, "p")
	r.workload.answer[id] = application.Workload{Phase: application.WorkloadFailed, ExitCode: 2}

	lost, err := r.op.DetectLost(context.Background())

	if err != nil || len(lost) != 0 || r.state(t, id) != domain.Failed {
		t.Fatalf("got lost %v, %v, state %s", lost, err, r.state(t, id))
	}
	run, _, _ := r.repo.Find(context.Background(), id)
	if code := run.ExitCode(); code == nil || *code != 2 {
		t.Errorf("got exit code %v", code)
	}
	if r.vault.has(id) || len(r.exec.stopped) != 0 {
		t.Errorf("inputs kept: %v, workload stopped: %v (it already ended)", r.vault.has(id), r.exec.stopped)
	}
}

func TestASilentRunWhoseJobSucceededIsCompleted(t *testing.T) {
	r := rigWithWorkloads(5, 5)
	id := r.silentRun(t, "p")
	r.workload.answer[id] = application.Workload{Phase: application.WorkloadSucceeded}

	lost, _ := r.op.DetectLost(context.Background())

	if len(lost) != 0 || r.state(t, id) != domain.Completed {
		t.Errorf("got lost %v, state %s", lost, r.state(t, id))
	}
}

func TestASilentRunWithoutAJobIsLost(t *testing.T) {
	r := rigWithWorkloads(5, 5)
	id := r.silentRun(t, "p")
	r.workload.answer[id] = application.Workload{Phase: application.WorkloadGone}

	lost, _ := r.op.DetectLost(context.Background())

	if len(lost) != 1 || r.state(t, id) != domain.Lost {
		t.Errorf("got lost %v, state %s", lost, r.state(t, id))
	}
}

func TestASilentRunWhosePodStillRunsIsLostAndItsWorkloadIsStopped(t *testing.T) {
	r := rigWithWorkloads(5, 5)
	id := r.silentRun(t, "p")
	r.workload.answer[id] = application.Workload{Phase: application.WorkloadActive}

	lost, _ := r.op.DetectLost(context.Background())

	if len(lost) != 1 || r.state(t, id) != domain.Lost || len(r.exec.stopped) != 1 {
		t.Errorf("got lost %v, state %s, stopped %v", lost, r.state(t, id), r.exec.stopped)
	}
}

func TestARunThatIsNotSilentIsNotObserved(t *testing.T) {
	r := rigWithWorkloads(5, 5)
	id := r.request(t, "p").Run.ID()
	r.hello(t, id)
	r.clock.advance(5 * time.Second)

	_, _ = r.op.DetectLost(context.Background())

	if len(r.workload.asked) != 0 || r.state(t, id) != domain.Running {
		t.Errorf("asked %v, state %s", r.workload.asked, r.state(t, id))
	}
}

func TestAClusterThatCannotAnswerLeavesTheSilentRunForTheNextPass(t *testing.T) {
	r := rigWithWorkloads(5, 5)
	unknown := r.silentRun(t, "p")
	down := errors.New("connection refused")
	r.workload.err[unknown] = down

	lost, err := r.op.DetectLost(context.Background())

	var dependency *application.DependencyError
	if !errors.As(err, &dependency) || dependency.Port != "workloads" || dependency.Op != "observe" || !errors.Is(err, down) {
		t.Errorf("got %v", err)
	}
	if len(lost) != 0 || r.state(t, unknown) != domain.Running {
		t.Errorf("got lost %v, state %s: a run is not decided without its workload", lost, r.state(t, unknown))
	}
}

func TestOneSilentRunThatCannotBeObservedDoesNotStopTheOthers(t *testing.T) {
	r := rigWithWorkloads(5, 5)
	first := r.request(t, "p").Run.ID()
	second := r.request(t, "q").Run.ID()
	r.hello(t, first)
	r.hello(t, second)
	r.clock.advance(31 * time.Second)
	r.workload.err[first] = errors.New("connection refused")
	r.workload.answer[second] = application.Workload{Phase: application.WorkloadGone}

	lost, err := r.op.DetectLost(context.Background())

	if err == nil || len(lost) != 1 || lost[0] != second {
		t.Errorf("got lost %v, %v", lost, err)
	}
}

// A workload that still prepares the run (clone, services of the stack) sends no heartbeat yet: the run is not lost. The
// engine bounds that wait.
func TestARunWhoseWorkloadIsStartingIsNotLost(t *testing.T) {
	r := rigWithWorkloads(5, 5)
	id := r.request(t, "p").Run.ID()
	r.clock.advance(5 * time.Minute)
	r.workload.answer[id] = application.Workload{Phase: application.WorkloadStarting}

	lost, err := r.op.DetectLost(context.Background())

	if err != nil || len(lost) != 0 || r.state(t, id).IsTerminal() || len(r.exec.stopped) != 0 {
		t.Errorf("got lost %v, %v, state %s, stopped %v", lost, err, r.state(t, id), r.exec.stopped)
	}
}

// The silence of a run counts from the start of its agent at the earliest: the pull of a large agent image leaves the run
// without a heartbeat for longer than the limit, and its agent then needs one interval to send its first one.
func TestARunWhoseAgentJustStartedIsNotLost(t *testing.T) {
	r := rigWithWorkloads(5, 5)
	id := r.silentRun(t, "p")
	r.clock.advance(15 * time.Second)
	r.workload.answer[id] = application.Workload{Phase: application.WorkloadActive, Since: r.clock.now.Add(-time.Second)}

	lost, err := r.op.DetectLost(context.Background())

	if err != nil || len(lost) != 0 || r.state(t, id).IsTerminal() || len(r.exec.stopped) != 0 {
		t.Errorf("got lost %v, %v, state %s, stopped %v", lost, err, r.state(t, id), r.exec.stopped)
	}
}

func TestARunWhoseAgentStartedLongerAgoThanTheLimitIsLost(t *testing.T) {
	r := rigWithWorkloads(5, 5)
	id := r.silentRun(t, "p")
	r.workload.answer[id] = application.Workload{Phase: application.WorkloadActive, Since: r.clock.now.Add(-31 * time.Second)}

	lost, err := r.op.DetectLost(context.Background())

	if err != nil || len(lost) != 1 || lost[0] != id {
		t.Errorf("got lost %v, %v", lost, err)
	}
}
