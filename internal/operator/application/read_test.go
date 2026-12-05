package application_test

import (
	"context"
	"errors"
	"reflect"
	"testing"
	"time"

	"github.com/gplanchat/susan/internal/operator/application"
	"github.com/gplanchat/susan/internal/operator/domain"
)

func (r *rig) addUsage(run domain.RunID, project domain.ProjectID, seq, total uint64, known bool) {
	r.usage.rows = append(r.usage.rows, domain.NewConsumption(domain.Consumption{
		Run: run, Project: project, Seq: seq, Step: "red", Provider: "anthropic", Model: "claude", Total: total,
		Input: total / 2, Output: total / 4, Cache: total / 4, BreakdownKnown: known, At: r.clock.now,
	}))
}

func TestGetGivesTheRunItsQueuePositionAndItsTokens(t *testing.T) {
	r := newRig(1, 1)
	first := r.request(t, "p").Run.ID()
	second := r.request(t, "p").Run.ID()
	r.addUsage(first, "p", 1, 400, true)
	r.addUsage(first, "p", 2, 200, true)
	r.addUsage(second, "p", 1, 999, true)

	running, err := r.op.Get(context.Background(), first)
	queued, _ := r.op.Get(context.Background(), second)

	if err != nil {
		t.Fatal(err)
	}
	want := application.RunUsage{Total: 600, Input: 300, Output: 150, Cache: 150, BreakdownKnown: true,
		Models: []domain.ModelUsage{{Model: "claude", Total: 600, Input: 300, Output: 150, Cache: 150, BreakdownKnown: true}}}
	if !reflect.DeepEqual(running.Usage, want) || running.QueuePosition != 0 || queued.QueuePosition != 1 {
		t.Errorf("got usage %+v position %d / %d", running.Usage, running.QueuePosition, queued.QueuePosition)
	}
}

func TestTheBreakdownOfARunIsUnknownWhenOneCallDoesNotGiveIt(t *testing.T) {
	r := newRig(2, 2)
	id := r.request(t, "p").Run.ID()
	r.addUsage(id, "p", 1, 400, true)
	r.addUsage(id, "p", 2, 100, false)

	got, _ := r.op.Get(context.Background(), id)

	if got.Usage.Total != 500 || got.Usage.BreakdownKnown {
		t.Errorf("got %+v", got.Usage)
	}
}

func TestARunWithoutAnyCallHasZeroTokensAndAKnownBreakdown(t *testing.T) {
	r := newRig(2, 2)
	id := r.request(t, "p").Run.ID()

	got, _ := r.op.Get(context.Background(), id)

	if got.Usage.Total != 0 || !got.Usage.BreakdownKnown {
		t.Errorf("got %+v", got.Usage)
	}
}

func TestGetOfAnUnknownRunIsRunNotFound(t *testing.T) {
	r := newRig(2, 2)

	_, err := r.op.Get(context.Background(), "nope")

	var missing *application.RunNotFoundError
	if !errors.As(err, &missing) {
		t.Errorf("got %v", err)
	}
}

func TestListFiltersByProjectAndStateAndPutsTheNewestFirst(t *testing.T) {
	r := newRig(5, 5)
	a1 := r.request(t, "p").Run.ID()
	r.clock.advance(time.Minute)
	b1 := r.request(t, "q").Run.ID()
	r.clock.advance(time.Minute)
	a2 := r.request(t, "p").Run.ID()
	r.hello(t, a1)
	_, _ = r.op.Receive(context.Background(), a1, application.AgentMessage{Result: &domain.Outcome{ExitCode: 0}})

	all, err := r.op.List(context.Background(), application.ListFilter{})
	inP, _ := r.op.List(context.Background(), application.ListFilter{Project: "p"})
	done, _ := r.op.List(context.Background(), application.ListFilter{State: domain.Completed})

	if err != nil {
		t.Fatal(err)
	}
	ids := func(l []application.Detail) (out []domain.RunID) {
		for _, d := range l {
			out = append(out, d.Run.ID())
		}
		return out
	}
	if got := ids(all); len(got) != 3 || got[0] != a2 || got[1] != b1 || got[2] != a1 {
		t.Errorf("all: got %v", got)
	}
	if got := ids(inP); len(got) != 2 || got[0] != a2 || got[1] != a1 {
		t.Errorf("project p: got %v", got)
	}
	if got := ids(done); len(got) != 1 || got[0] != a1 {
		t.Errorf("completed: got %v", got)
	}
}

func TestReadingFailsWithTheCauseWhenTheStoresCannotAnswer(t *testing.T) {
	r := newRig(2, 2)
	id := r.request(t, "p").Run.ID()
	down := errors.New("connection refused")
	r.repo.fail = down

	_, getErr := r.op.Get(context.Background(), id)
	_, listErr := r.op.List(context.Background(), application.ListFilter{})

	for name, err := range map[string]error{"get": getErr, "list": listErr} {
		var dependency *application.DependencyError
		if !errors.As(err, &dependency) || dependency.Port != "runs" || !errors.Is(err, down) {
			t.Errorf("%s: got %v", name, err)
		}
	}
}
