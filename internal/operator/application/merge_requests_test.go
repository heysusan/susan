package application_test

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"slices"
	"testing"
	"time"

	"github.com/gplanchat/susan/internal/operator/application"
	"github.com/gplanchat/susan/internal/operator/domain"
)

// mergeForge answers Get with reads in order (the last one repeats) and Merge with merges in order; it counts the writes.
type mergeForge struct {
	reads   []application.MergeRequest
	merges  []error // nil gives the merged commit m1
	gets    int
	opens   int
	merged  []string // commit of each Merge call
	deletes []bool   // deleteBranch of each Merge call
	onGet   func()   // called by each Get before it answers, when set
	tokens  []string // token of each forge call, in order
}

func (f *mergeForge) Merged(_ context.Context, _, token, _, _ string) (bool, error) {
	f.tokens = append(f.tokens, token)
	return false, nil
}

func (f *mergeForge) Open(_ context.Context, _, token, branch, base string) (application.MergeRequest, error) {
	f.tokens = append(f.tokens, token)
	f.opens++
	return application.MergeRequest{Number: 7, HeadBranch: branch, Base: base, Settled: true}, nil
}

func (f *mergeForge) Get(_ context.Context, _, token string, _ int) (application.MergeRequest, error) {
	f.tokens = append(f.tokens, token)
	i := min(f.gets, len(f.reads)-1)
	f.gets++
	if f.onGet != nil {
		f.onGet()
	}
	return f.reads[i], nil
}

func (f *mergeForge) Merge(_ context.Context, _, token string, _ int, commit string, deleteBranch bool) (string, error) {
	f.tokens = append(f.tokens, token)
	i := len(f.merged)
	f.merged = append(f.merged, commit)
	f.deletes = append(f.deletes, deleteBranch)
	if i < len(f.merges) && f.merges[i] != nil {
		return "", f.merges[i]
	}
	return "m1", nil
}

func (f *mergeForge) DefaultBranch(_ context.Context, _, token string) (string, error) {
	f.tokens = append(f.tokens, token)
	return "main", nil
}

type mergeTokens struct{}

// Token returns tok for proj-a and project-<name> for any other project.
func (mergeTokens) Token(_ context.Context, project domain.ProjectID) (string, error) {
	if project == "proj-a" {
		return "tok", nil
	}
	return "project-" + string(project), nil
}

type mergeSource struct{}

func (mergeSource) Projects(context.Context) ([]application.ProjectRepository, error) {
	return []application.ProjectRepository{
		{Name: "proj-a", Repository: "susan/proj-a"},
		{Name: "susan", Repository: "heysusan/susan-dev"},
		{Name: "gladia", Repository: "heysusan/gladia"},
	}, nil
}

// mergeClock advances its time by the duration of each Sleep; onSleep, when set, runs first and Sleep then returns
// the error of the context, as a real wait does when the context ends.
type mergeClock struct {
	now     time.Time
	onSleep func()
}

func (c *mergeClock) Now() time.Time { return c.now }
func (c *mergeClock) Sleep(ctx context.Context, d time.Duration) error {
	if c.onSleep != nil {
		c.onSleep()
	}
	c.now = c.now.Add(d)
	return ctx.Err()
}

func mergeService(f *mergeForge) (*application.Service, *mergeClock) {
	clock := &mergeClock{now: time.Date(2026, 11, 26, 10, 0, 0, 0, time.UTC)}
	return &application.Service{Forge: f, Tokens: mergeTokens{}, Projects: mergeSource{}, Clock: clock.Now, Sleep: clock.Sleep}, clock
}

func request(head string, settled bool) application.MergeRequest {
	return application.MergeRequest{Number: 7, Head: head, HeadBranch: "change/export-csv", Base: "main", Settled: settled}
}

func TestMergeAtWaitsForTheHead(t *testing.T) {
	t.Run("a head that reaches the tested commit on the third read is merged once", func(t *testing.T) {
		f := &mergeForge{reads: []application.MergeRequest{request("old111", true), request("old111", false), request("abc123", true)}}
		s, _ := mergeService(f)
		got, err := s.MergeAt(context.Background(), "proj-a", 7, "abc123")
		if err != nil {
			t.Fatalf("MergeAt error = %v, want nil", err)
		}
		if got != "m1" {
			t.Errorf("merged commit = %q, want m1", got)
		}
		if f.gets != 3 {
			t.Errorf("reads = %d, want 3", f.gets)
		}
		if len(f.merged) != 1 || f.merged[0] != "abc123" {
			t.Errorf("merges = %v, want one merge at abc123", f.merged)
		}
	})

	t.Run("a head still another commit after 60 s gives HeadMovedError and no merge", func(t *testing.T) {
		f := &mergeForge{reads: []application.MergeRequest{request("other1", true)}}
		s, clock := mergeService(f)
		start := clock.now
		_, err := s.MergeAt(context.Background(), "proj-a", 7, "abc123")
		var moved *application.HeadMovedError
		if !errors.As(err, &moved) {
			t.Fatalf("MergeAt error = %#v, want HeadMovedError", err)
		}
		if len(f.merged) != 0 {
			t.Errorf("merges = %v, want none", f.merged)
		}
		if waited := clock.now.Sub(start); waited < 58*time.Second || waited > 62*time.Second {
			t.Errorf("waited %v, want about 60 s", waited)
		}
	})

	t.Run("a MergeCheckingError then a success merges", func(t *testing.T) {
		f := &mergeForge{
			reads:  []application.MergeRequest{request("abc123", true)},
			merges: []error{&application.MergeCheckingError{Err: errors.New("checking")}},
		}
		s, _ := mergeService(f)
		got, err := s.MergeAt(context.Background(), "proj-a", 7, "abc123")
		if err != nil {
			t.Fatalf("MergeAt error = %v, want nil", err)
		}
		if got != "m1" {
			t.Errorf("merged commit = %q, want m1", got)
		}
		if len(f.merged) != 2 {
			t.Errorf("merge calls = %d, want 2", len(f.merged))
		}
	})
}

func TestMergeRequestBranchCheck(t *testing.T) {
	for _, branch := range []string{"feat/export-csv", "fix/login", "docs/export-csv", "change/export-csv", "docs/propose-export-csv"} {
		t.Run(branch+" passes the check", func(t *testing.T) {
			f := &mergeForge{reads: []application.MergeRequest{request("abc123", true)}}
			s, _ := mergeService(f)
			if _, err := s.OpenMergeRequest(context.Background(), "proj-a", branch); err != nil {
				t.Errorf("OpenMergeRequest error = %#v, want nil", err)
			}
			if _, _, err := s.MergeState(context.Background(), "proj-a", branch, "abc123"); err != nil {
				t.Errorf("MergeState error = %#v, want nil", err)
			}
			if f.opens != 1 {
				t.Errorf("opens = %d, want 1", f.opens)
			}
		})
	}

	for _, branch := range []string{"main", "feature/x", "wip/x", "feat/../x", "feat/", "change/../x"} {
		t.Run(branch+" gives BranchNotMergeableError and no forge write", func(t *testing.T) {
			f := &mergeForge{reads: []application.MergeRequest{request("abc123", true)}}
			s, _ := mergeService(f)
			var e *application.BranchNotMergeableError
			if _, err := s.OpenMergeRequest(context.Background(), "proj-a", branch); !errors.As(err, &e) || e.Branch != branch {
				t.Errorf("OpenMergeRequest error = %#v, want BranchNotMergeableError{%q}", err, branch)
			}
			if _, _, err := s.MergeState(context.Background(), "proj-a", branch, "abc123"); !errors.As(err, &e) || e.Branch != branch {
				t.Errorf("MergeState error = %#v, want BranchNotMergeableError{%q}", err, branch)
			}
			if f.opens != 0 || len(f.merged) != 0 {
				t.Errorf("forge writes: %d opens, %d merges, want none", f.opens, len(f.merged))
			}
		})
	}

	t.Run("a request whose head branch is feature/x gives BranchNotMergeableError and no forge write", func(t *testing.T) {
		r := request("abc123", true)
		r.HeadBranch = "feature/x"
		f := &mergeForge{reads: []application.MergeRequest{r}}
		s, _ := mergeService(f)
		_, err := s.MergeAt(context.Background(), "proj-a", 7, "abc123")
		var e *application.BranchNotMergeableError
		if !errors.As(err, &e) || e.Branch != "feature/x" {
			t.Fatalf("MergeAt error = %#v, want BranchNotMergeableError{feature/x}", err)
		}
		if f.opens != 0 || len(f.merged) != 0 {
			t.Errorf("forge writes: %d opens, %d merges, want none", f.opens, len(f.merged))
		}
	})

	t.Run("a merge of docs/propose-export-csv reaches the forge with deleteBranch true", func(t *testing.T) {
		r := request("abc123", true)
		r.HeadBranch = "docs/propose-export-csv"
		f := &mergeForge{reads: []application.MergeRequest{r}}
		s, _ := mergeService(f)
		if _, err := s.MergeAt(context.Background(), "proj-a", 7, "abc123"); err != nil {
			t.Fatalf("MergeAt error = %#v, want nil", err)
		}
		if len(f.deletes) != 1 || !f.deletes[0] {
			t.Errorf("deleteBranch of the merges = %v, want [true]", f.deletes)
		}
	})

	t.Run("a merge of feat/export-csv passes deleteBranch false", func(t *testing.T) {
		r := request("abc123", true)
		r.HeadBranch = "feat/export-csv"
		f := &mergeForge{reads: []application.MergeRequest{r}}
		s, _ := mergeService(f)
		if _, err := s.MergeAt(context.Background(), "proj-a", 7, "abc123"); err != nil {
			t.Fatalf("MergeAt error = %#v, want nil", err)
		}
		if len(f.deletes) != 1 || f.deletes[0] {
			t.Errorf("deleteBranch of the merges = %v, want [false]", f.deletes)
		}
	})
}

func TestMergeAtPendingAtTheDeadline(t *testing.T) {
	t.Run("a head at the tested commit never settled within 60 s gives MergePendingError and no merge", func(t *testing.T) {
		f := &mergeForge{reads: []application.MergeRequest{request("abc123", false)}}
		s, clock := mergeService(f)
		start := clock.now
		_, err := s.MergeAt(context.Background(), "proj-a", 7, "abc123")
		var pending *application.MergePendingError
		if !errors.As(err, &pending) {
			t.Fatalf("MergeAt error = %#v, want MergePendingError", err)
		}
		if len(f.merged) != 0 {
			t.Errorf("merges = %v, want none", f.merged)
		}
		if waited := clock.now.Sub(start); waited < 58*time.Second || waited > 62*time.Second {
			t.Errorf("waited %v, want about 60 s", waited)
		}
	})

	t.Run("a MergeCheckingError on every try until 60 s gives MergePendingError wrapping it", func(t *testing.T) {
		checking := &application.MergeCheckingError{Err: errors.New("checking")}
		merges := make([]error, 100)
		for i := range merges {
			merges[i] = checking
		}
		f := &mergeForge{reads: []application.MergeRequest{request("abc123", true)}, merges: merges}
		s, _ := mergeService(f)
		_, err := s.MergeAt(context.Background(), "proj-a", 7, "abc123")
		var pending *application.MergePendingError
		if !errors.As(err, &pending) {
			t.Fatalf("MergeAt error = %#v, want MergePendingError", err)
		}
		if pending.Err != checking {
			t.Errorf("MergePendingError.Err = %#v, want the MergeCheckingError", pending.Err)
		}
		if !errors.Is(err, checking) {
			t.Errorf("errors.Is(err, MergeCheckingError) = false, want true")
		}
	})

	t.Run("a settled request whose head is still another commit at 60 s gives HeadMovedError", func(t *testing.T) {
		f := &mergeForge{reads: []application.MergeRequest{request("other1", true)}}
		s, _ := mergeService(f)
		_, err := s.MergeAt(context.Background(), "proj-a", 7, "abc123")
		var moved *application.HeadMovedError
		if !errors.As(err, &moved) {
			t.Fatalf("MergeAt error = %#v, want HeadMovedError", err)
		}
		var pending *application.MergePendingError
		if errors.As(err, &pending) {
			t.Errorf("MergeAt error = %#v, want no MergePendingError", err)
		}
		if len(f.merged) != 0 {
			t.Errorf("merges = %v, want none", f.merged)
		}
	})
}

func TestMergeAtStopsWhenTheContextEnds(t *testing.T) {
	t.Run("a context cancelled during the wait between two reads gives MergePendingError wrapping context.Canceled and no merge", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		f := &mergeForge{reads: []application.MergeRequest{request("old111", true), request("abc123", true)}}
		s, clock := mergeService(f)
		clock.onSleep = cancel
		_, err := s.MergeAt(ctx, "proj-a", 7, "abc123")
		var pending *application.MergePendingError
		if !errors.As(err, &pending) {
			t.Fatalf("MergeAt error = %#v, want MergePendingError", err)
		}
		if !errors.Is(err, context.Canceled) {
			t.Errorf("MergeAt error = %#v, want it to wrap context.Canceled", err)
		}
		if len(f.merged) != 0 {
			t.Errorf("merges = %v, want none", f.merged)
		}
	})

	t.Run("a context cancelled after a read that finds abc123 settled gives MergePendingError wrapping context.Canceled and no merge", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		f := &mergeForge{reads: []application.MergeRequest{request("abc123", true)}, onGet: cancel}
		s, _ := mergeService(f)
		_, err := s.MergeAt(ctx, "proj-a", 7, "abc123")
		var pending *application.MergePendingError
		if !errors.As(err, &pending) {
			t.Fatalf("MergeAt error = %#v, want MergePendingError", err)
		}
		if !errors.Is(err, context.Canceled) {
			t.Errorf("MergeAt error = %#v, want it to wrap context.Canceled", err)
		}
		if len(f.merged) != 0 {
			t.Errorf("merges = %v, want none", f.merged)
		}
	})
}

// gatedService is the merge service of a forge where susan is gated and gladia is not.
func gatedService(f *mergeForge, gateToken func(context.Context) (string, error)) *application.Service {
	s, _ := mergeService(f)
	s.GateToken = gateToken
	s.GateProjects = []domain.ProjectID{"susan"}
	return s
}

func gateTokenOf(token string) func(context.Context) (string, error) {
	return func(context.Context) (string, error) { return token, nil }
}

// mergeCalls runs the three merge methods of the service for project, on change/export-csv.
func mergeCalls(s *application.Service, project domain.ProjectID) map[string]error {
	ctx := context.Background()
	_, _, stateErr := s.MergeState(ctx, project, "change/export-csv", "abc123")
	_, openErr := s.OpenMergeRequest(ctx, project, "change/export-csv")
	_, mergeErr := s.MergeAt(ctx, project, 7, "abc123")
	return map[string]error{"MergeState": stateErr, "OpenMergeRequest": openErr, "MergeAt": mergeErr}
}

func TestMergeUsesTheGateToken(t *testing.T) {
	t.Run("a gated project reaches the forge with the token of GateToken, never the one of Tokens", func(t *testing.T) {
		f := &mergeForge{reads: []application.MergeRequest{request("abc123", true)}}
		s := gatedService(f, gateTokenOf("gate-token"))
		for method, err := range mergeCalls(s, "susan") {
			if err != nil {
				t.Errorf("%s error = %#v, want nil", method, err)
			}
		}
		if len(f.tokens) == 0 {
			t.Fatalf("forge calls = 0, want the calls of the three methods")
		}
		for i, token := range f.tokens {
			if token != "gate-token" {
				t.Errorf("token of forge call %d = %q, want gate-token", i, token)
			}
		}
	})

	t.Run("a project not listed in GateProjects reaches the forge with the token of Tokens", func(t *testing.T) {
		f := &mergeForge{reads: []application.MergeRequest{request("abc123", true)}}
		s := gatedService(f, gateTokenOf("gate-token"))
		for method, err := range mergeCalls(s, "gladia") {
			if err != nil {
				t.Errorf("%s error = %#v, want nil", method, err)
			}
		}
		if len(f.tokens) == 0 {
			t.Fatalf("forge calls = 0, want the calls of the three methods")
		}
		for i, token := range f.tokens {
			if token != "project-gladia" {
				t.Errorf("token of forge call %d = %q, want project-gladia", i, token)
			}
		}
	})
}

func TestMergeWithoutGateToken(t *testing.T) {
	t.Run("a gated project with a nil GateToken gives GateNotConfiguredError and no forge call", func(t *testing.T) {
		f := &mergeForge{reads: []application.MergeRequest{request("abc123", true)}}
		s := gatedService(f, nil)
		for method, err := range mergeCalls(s, "susan") {
			var e *application.GateNotConfiguredError
			if !errors.As(err, &e) {
				t.Errorf("%s error = %#v, want GateNotConfiguredError", method, err)
			}
		}
		if len(f.tokens) != 0 {
			t.Errorf("forge calls = %d with tokens %v, want none", len(f.tokens), f.tokens)
		}
	})

	t.Run("a GateToken that returns GateTokenMissingError gives GateNotConfiguredError wrapping it and no forge call", func(t *testing.T) {
		missing := &application.GateTokenMissingError{Path: "/run/secrets/nexus-gate/token", Err: os.ErrNotExist}
		f := &mergeForge{reads: []application.MergeRequest{request("abc123", true)}}
		s := gatedService(f, func(context.Context) (string, error) { return "", missing })
		for method, err := range mergeCalls(s, "susan") {
			var e *application.GateNotConfiguredError
			if !errors.As(err, &e) {
				t.Errorf("%s error = %#v, want GateNotConfiguredError", method, err)
				continue
			}
			var m *application.GateTokenMissingError
			if !errors.As(e.Err, &m) || m != missing {
				t.Errorf("%s GateNotConfiguredError.Err = %#v, want the GateTokenMissingError", method, e.Err)
			}
		}
		if len(f.tokens) != 0 {
			t.Errorf("forge calls = %d with tokens %v, want none", len(f.tokens), f.tokens)
		}
	})
}

func TestChangeTypesMatchTheProjects(t *testing.T) {
	t.Run("changeTypes equals the change types of the projects hexagon, in their order", func(t *testing.T) {
		data, err := os.ReadFile("../../projects/domain/testdata/change-types.json")
		if err != nil {
			t.Fatalf("read change-types.json: %v", err)
		}
		var want []string
		if err := json.Unmarshal(data, &want); err != nil {
			t.Fatalf("decode change-types.json: %v", err)
		}
		if got := application.ChangeTypes(); !slices.Equal(got, want) {
			t.Errorf("changeTypes = %v, want %v", got, want)
		}
	})
}
