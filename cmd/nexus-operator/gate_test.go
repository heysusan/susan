package main

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"testing"
	"time"

	"github.com/gplanchat/susan/internal/operator/application"
	"github.com/gplanchat/susan/internal/operator/domain"
)

// gateCall is one call of EnsureGate, with the deadline of its context.
type gateCall struct {
	project     domain.ProjectID
	repository  domain.RepositoryName
	deadline    time.Time
	hasDeadline bool
}

// recordingGate records the calls of EnsureGate and returns the error set for a project.
type recordingGate struct {
	calls []gateCall
	fail  map[domain.ProjectID]error
}

func (g *recordingGate) EnsureGate(ctx context.Context, project domain.ProjectID, repository domain.RepositoryName) error {
	deadline, ok := ctx.Deadline()
	g.calls = append(g.calls, gateCall{project: project, repository: repository, deadline: deadline, hasDeadline: ok})
	return g.fail[project]
}

// gateProjects is a ProjectSource that returns fixed projects or an error.
type gateProjects struct {
	projects []application.ProjectRepository
	err      error
}

func (s gateProjects) Projects(context.Context) ([]application.ProjectRepository, error) {
	return s.projects, s.err
}

// errGateListFailed stands for a failure of the project list.
type errGateListFailed struct{}

func (errGateListFailed) Error() string { return "the project list failed" }

func twoGateProjects() gateProjects {
	return gateProjects{projects: []application.ProjectRepository{
		{Name: "susan", Repository: "heysusan/susan-dev"},
		{Name: "gladia", Repository: "heysusan/gladia"},
	}}
}

func gateLogLines(t *testing.T, logs *bytes.Buffer) []map[string]any {
	t.Helper()
	var lines []map[string]any
	for _, raw := range bytes.Split(bytes.TrimSpace(logs.Bytes()), []byte("\n")) {
		if len(raw) == 0 {
			continue
		}
		var line map[string]any
		if err := json.Unmarshal(raw, &line); err != nil {
			t.Fatalf("log line %q is not JSON: %v", raw, err)
		}
		lines = append(lines, line)
	}
	return lines
}

func mustRepository(t *testing.T, s string) domain.RepositoryName {
	t.Helper()
	r, err := domain.ParseRepository(s)
	if err != nil {
		t.Fatalf("ParseRepository(%q): %v", s, err)
	}
	return r
}

func TestEnsureGateAtStart(t *testing.T) {
	t.Run("each project is passed with its parsed repository", func(t *testing.T) {
		g := &recordingGate{}
		ensureGateAtStart(context.Background(), g, twoGateProjects(), slog.New(slog.NewJSONHandler(&bytes.Buffer{}, nil)))

		want := []gateCall{
			{project: "susan", repository: mustRepository(t, "heysusan/susan-dev")},
			{project: "gladia", repository: mustRepository(t, "heysusan/gladia")},
		}
		if len(g.calls) != len(want) {
			t.Fatalf("EnsureGate called %d times, want %d: %+v", len(g.calls), len(want), g.calls)
		}
		for i, w := range want {
			if g.calls[i].project != w.project || g.calls[i].repository != w.repository {
				t.Errorf("call %d = %s %s, want %s %s", i, g.calls[i].project, g.calls[i].repository, w.project, w.repository)
			}
		}
	})

	t.Run("an error on one project is logged at Warn and the next project is still served", func(t *testing.T) {
		var logs bytes.Buffer
		g := &recordingGate{fail: map[domain.ProjectID]error{
			"susan": &application.GateSetupError{Project: "susan", Err: errGateListFailed{}},
		}}
		ensureGateAtStart(context.Background(), g, twoGateProjects(), slog.New(slog.NewJSONHandler(&logs, nil)))

		if len(g.calls) != 2 || g.calls[1].project != "gladia" {
			t.Fatalf("calls = %+v, want susan then gladia", g.calls)
		}
		var found bool
		for _, line := range gateLogLines(t, &logs) {
			if line["level"] == "WARN" && line["project"] == "susan" {
				if _, ok := line["cause"]; !ok {
					t.Errorf("Warn line %v has no cause", line)
				}
				found = true
			}
		}
		if !found {
			t.Errorf("no Warn line with project=susan in %q", logs.String())
		}
	})

	t.Run("the context passed to EnsureGate has a deadline at most 60 s away", func(t *testing.T) {
		g := &recordingGate{}
		start := time.Now()
		ensureGateAtStart(context.Background(), g, twoGateProjects(), slog.New(slog.NewJSONHandler(&bytes.Buffer{}, nil)))

		if len(g.calls) == 0 {
			t.Fatal("EnsureGate was not called")
		}
		for _, c := range g.calls {
			if !c.hasDeadline {
				t.Errorf("context of %s has no deadline", c.project)
				continue
			}
			if c.deadline.Sub(start) > 60*time.Second {
				t.Errorf("deadline of %s is %s away, want at most 60s", c.project, c.deadline.Sub(start))
			}
		}
	})

	t.Run("a list error is logged and nothing is called", func(t *testing.T) {
		var logs bytes.Buffer
		g := &recordingGate{}
		ensureGateAtStart(context.Background(), g, gateProjects{err: errGateListFailed{}}, slog.New(slog.NewJSONHandler(&logs, nil)))

		if len(g.calls) != 0 {
			t.Errorf("EnsureGate called %d times, want none", len(g.calls))
		}
		var found bool
		for _, line := range gateLogLines(t, &logs) {
			if line["level"] == "WARN" {
				if _, ok := line["cause"]; ok {
					found = true
				}
			}
		}
		if !found {
			t.Errorf("no Warn line with a cause in %q", logs.String())
		}
	})
}

