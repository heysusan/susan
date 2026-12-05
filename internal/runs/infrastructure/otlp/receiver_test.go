package otlp_test

import (
	"context"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gplanchat/susan/internal/runs/infrastructure/otlp"
)

type logs struct {
	mu sync.Mutex
	sb strings.Builder
}

func (l *logs) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.sb.Write(p)
}

func (l *logs) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.sb.String()
}

var t0 = time.Date(2026, 10, 27, 8, 0, 0, 0, time.UTC)

func receiver(l *logs, opts ...otlp.Option) *otlp.Receiver {
	return otlp.New(slog.New(slog.NewTextHandler(l, &slog.HandlerOptions{Level: slog.LevelDebug})), opts...)
}

func run(trace, span, parent, exec, service string, start, end int) otlp.Span {
	return otlp.Span{
		TraceID: trace, SpanID: span, ParentSpanID: parent, Service: service,
		Start: t0.Add(time.Duration(start) * time.Second), End: t0.Add(time.Duration(end) * time.Second),
		WorkflowName: "demo", ExecutionID: exec,
	}
}

func step(trace, span, parent, name string, start, end int) otlp.Span {
	return otlp.Span{
		TraceID: trace, SpanID: span, ParentSpanID: parent, StepName: name,
		Start: t0.Add(time.Duration(start) * time.Second), End: t0.Add(time.Duration(end) * time.Second),
	}
}

func TestAFinishedTracedRunComesWithItsStepsAndExactTimesAndNoOutcome(t *testing.T) {
	r := receiver(&logs{})
	r.Add([]otlp.Span{step("t1", "s1", "root", "fetch", 1, 3), step("t1", "s2", "root", "publish", 3, 6)})
	r.Add([]otlp.Span{run("t1", "root", "", "r1", "park", 0, 7)})

	obs := r.Observations()
	if len(obs) != 1 {
		t.Fatalf("observations = %+v", obs)
	}
	o := obs[0]
	if o.ID != "r1" || o.Workflow != "demo" || o.Project != "park" || !o.StartedAt.Equal(t0) || !o.FinishedAt.Equal(t0.Add(7*time.Second)) {
		t.Fatalf("observation = %+v", o)
	}
	if len(o.Steps) != 2 || o.Steps[0].Name != "fetch" || o.Steps[1].Name != "publish" ||
		!o.Steps[0].StartedAt.Equal(t0.Add(time.Second)) || !o.Steps[0].FinishedAt.Equal(t0.Add(3*time.Second)) {
		t.Fatalf("steps = %+v", o.Steps)
	}

	snaps, err := r.Snapshots(context.Background())
	if err != nil || len(snaps) != 1 {
		t.Fatalf("snapshots = %+v, err %v", snaps, err)
	}
	s := snaps[0]
	if s.Status == "completed" || s.Status == "failed" || s.Status == "running" {
		t.Fatalf("the spans say nothing of the outcome, the run must not claim %q", s.Status)
	}
	for _, st := range s.Steps {
		if st.Status == "completed" || st.Status == "failed" {
			t.Fatalf("the step %q claims an outcome: %+v", st.Name, st)
		}
	}
	if s.Project != "park" || s.FinishedAt.IsZero() {
		t.Fatalf("snapshot = %+v", s)
	}
}

func TestStepsArrivingAfterTheRootAreAttachedToTheRun(t *testing.T) {
	r := receiver(&logs{})
	r.Add([]otlp.Span{run("t1", "root", "", "r1", "park", 0, 7)})
	r.Add([]otlp.Span{step("t1", "s1", "root", "late", 1, 2)})
	if obs := r.Observations(); len(obs) != 1 || len(obs[0].Steps) != 1 {
		t.Fatalf("observations = %+v", obs)
	}
}

func TestAStepWithoutItsRunIsNotARun(t *testing.T) {
	r := receiver(&logs{})
	r.Add([]otlp.Span{step("t1", "s1", "root", "fetch", 1, 3)})
	if obs := r.Observations(); len(obs) != 0 {
		t.Fatalf("observations = %+v", obs)
	}
}

func TestASpanOfAnotherApplicationIsIgnoredAndTheNextOnesAreKept(t *testing.T) {
	l := &logs{}
	r := receiver(l)
	r.Add([]otlp.Span{
		{TraceID: "t9", SpanID: "x", Service: "shop", Start: t0, End: t0.Add(time.Second)},
		run("t1", "root", "", "r1", "park", 0, 7),
	})
	if obs := r.Observations(); len(obs) != 1 || obs[0].ID != "r1" {
		t.Fatalf("observations = %+v", obs)
	}
	if !strings.Contains(l.String(), "ignored") {
		t.Fatalf("the ignored span was not logged: %q", l.String())
	}
}

func TestARunWithoutExecutionIDIsIgnored(t *testing.T) {
	r := receiver(&logs{})
	r.Add([]otlp.Span{run("t1", "root", "", "", "park", 0, 7)})
	if obs := r.Observations(); len(obs) != 0 {
		t.Fatalf("observations = %+v", obs)
	}
}

func TestTwoServicesGiveTwoProjects(t *testing.T) {
	r := receiver(&logs{})
	r.Add([]otlp.Span{run("t1", "a", "", "r1", "park", 0, 1), run("t2", "b", "", "r2", "shop", 0, 1)})
	projects := map[string]string{}
	for _, o := range r.Observations() {
		projects[string(o.ID)] = o.Project
	}
	if projects["r1"] != "park" || projects["r2"] != "shop" {
		t.Fatalf("projects = %+v", projects)
	}
}

func TestASubWorkflowNamesTheRunOfItsParentWhicheverEndsFirst(t *testing.T) {
	r := receiver(&logs{})
	// The child ends first, so its root arrives before its parent's.
	r.Add([]otlp.Span{run("t1", "child", "root", "r2", "park", 2, 4)})
	if obs := r.Observations(); len(obs) != 1 || obs[0].ParentID != "" {
		t.Fatalf("the parent is not known yet: %+v", obs)
	}
	r.Add([]otlp.Span{run("t1", "root", "", "r1", "park", 0, 7)})
	parents := map[string]string{}
	for _, o := range r.Observations() {
		parents[string(o.ID)] = string(o.ParentID)
	}
	if parents["r2"] != "r1" || parents["r1"] != "" {
		t.Fatalf("parents = %+v", parents)
	}
}

type clock struct{ now time.Time }

func (c *clock) Now() time.Time { return c.now }

func TestATraceWithoutItsRootIsDroppedAfterTheRetentionAndTheCountIsLogged(t *testing.T) {
	l, c := &logs{}, &clock{now: t0}
	r := receiver(l, otlp.WithRetention(time.Minute), otlp.WithClock(c.Now))
	r.Add([]otlp.Span{step("t1", "s1", "root", "a", 1, 2), step("t1", "s2", "root", "b", 2, 3)})
	c.now = t0.Add(2 * time.Minute)
	r.Add(nil)
	if !strings.Contains(l.String(), "abandoned") || !strings.Contains(l.String(), "spans=2") {
		t.Fatalf("log = %q", l.String())
	}
	r.Add([]otlp.Span{run("t1", "root", "", "r1", "park", 0, 7)})
	if obs := r.Observations(); len(obs) != 1 || len(obs[0].Steps) != 0 {
		t.Fatalf("the dropped steps came back: %+v", obs)
	}
}

func TestAFinishedTraceIsForgottenAfterTheRetentionWithoutNoise(t *testing.T) {
	l, c := &logs{}, &clock{now: t0}
	r := receiver(l, otlp.WithRetention(time.Minute), otlp.WithClock(c.Now))
	r.Add([]otlp.Span{run("t1", "root", "", "r1", "park", 0, 7)})
	c.now = t0.Add(2 * time.Minute)
	if obs := r.Observations(); len(obs) != 0 {
		t.Fatalf("observations = %+v", obs)
	}
	if strings.Contains(l.String(), "abandoned") {
		t.Fatalf("nothing was abandoned: %q", l.String())
	}
}

func TestAtTheLimitTheOldestTraceIsDroppedAndLogged(t *testing.T) {
	l, c := &logs{}, &clock{now: t0}
	r := receiver(l, otlp.WithMaxTraces(2), otlp.WithClock(c.Now))
	r.Add([]otlp.Span{step("old", "s", "root", "a", 1, 2)})
	c.now = t0.Add(time.Second)
	r.Add([]otlp.Span{step("mid", "s", "root", "a", 1, 2)})
	c.now = t0.Add(2 * time.Second)
	r.Add([]otlp.Span{step("new", "s", "root", "a", 1, 2)})
	if !strings.Contains(l.String(), "trace=old") || strings.Contains(l.String(), "trace=mid") {
		t.Fatalf("log = %q", l.String())
	}
	r.Add([]otlp.Span{run("mid", "root", "", "r-mid", "park", 0, 1)})
	obs := r.Observations()
	if len(obs) != 1 || len(obs[0].Steps) != 1 {
		t.Fatalf("the steps of the newer trace were lost: %+v", obs)
	}
}
