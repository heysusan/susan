package application_test

import (
	"context"
	"errors"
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
}

func (f *mergeForge) Merged(context.Context, string, string, string, string) (bool, error) {
	return false, nil
}

func (f *mergeForge) Open(_ context.Context, _, _, branch, base string) (application.MergeRequest, error) {
	f.opens++
	return application.MergeRequest{Number: 7, HeadBranch: branch, Base: base, Settled: true}, nil
}

func (f *mergeForge) Get(context.Context, string, string, int) (application.MergeRequest, error) {
	i := min(f.gets, len(f.reads)-1)
	f.gets++
	if f.onGet != nil {
		f.onGet()
	}
	return f.reads[i], nil
}

func (f *mergeForge) Merge(_ context.Context, _, _ string, _ int, commit string, deleteBranch bool) (string, error) {
	i := len(f.merged)
	f.merged = append(f.merged, commit)
	f.deletes = append(f.deletes, deleteBranch)
	if i < len(f.merges) && f.merges[i] != nil {
		return "", f.merges[i]
	}
	return "m1", nil
}

func (f *mergeForge) DefaultBranch(context.Context, string, string) (string, error) {
	return "main", nil
}

type mergeTokens struct{}

func (mergeTokens) Token(context.Context, domain.ProjectID) (string, error) { return "tok", nil }

type mergeSource struct{}

func (mergeSource) Projects(context.Context) ([]application.ProjectRepository, error) {
	return []application.ProjectRepository{{Name: "proj-a", Repository: "susan/proj-a"}}, nil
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
	for _, branch := range []string{"feat/export-csv", "fix/login", "change/export-csv", "docs/propose-export-csv"} {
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

	for _, branch := range []string{"feature/x", "wip/x", "main", "feat/../x", "change/../x"} {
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
