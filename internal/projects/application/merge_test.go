package application_test

import (
	"context"
	"errors"
	"reflect"
	"slices"
	"strconv"
	"testing"
	"time"

	"github.com/gplanchat/susan/internal/projects/application"
	"github.com/gplanchat/susan/internal/projects/domain"
)

// fakeHeads is a BranchHeadReader that knows the heads of the branches of the project susan, and fails with errs[branch]
// for a branch listed there. asked records the branches read.
type fakeHeads struct {
	heads map[string]string
	errs  map[string]error
	asked []string
}

func (f *fakeHeads) Head(_ context.Context, project, branch string) (string, bool, error) {
	f.asked = append(f.asked, project+"/"+branch)
	if err := f.errs[branch]; err != nil {
		return "", false, err
	}
	if project != "susan" && project != "heysusan/susan-dev" {
		return "", false, nil
	}
	sha, found := f.heads[branch]
	return sha, found, nil
}

// fakeGate is a GateReader whose heads are those of fakeHeads, whose default branch main is at ba5e001 unless
// defaultErr is set, and whose branch changes the tooling paths of tooling. toolingAsked records the reads of Tooling.
type fakeGate struct {
	*fakeHeads
	defaultErr   error
	base         string // the head of main when set, ba5e001 otherwise
	tooling      []string
	toolingAsked []string
}

func (f *fakeGate) DefaultHead(context.Context, string) (string, string, error) {
	if f.defaultErr != nil {
		return "", "", f.defaultErr
	}
	if f.base != "" {
		return "main", f.base, nil
	}
	return "main", "ba5e001", nil
}

func (f *fakeGate) Tooling(_ context.Context, project, head, main string) ([]string, error) {
	f.toolingAsked = append(f.toolingAsked, project+"@"+head+".."+main)
	return f.tooling, nil
}

const mergeImage = "localhost:32000/nexus/nexus-runner-flow-go:1"

// mergeRig holds s1, an item of susan/export-csv, with the evidence and the progress that each case sets. item is the
// item whose merge the case checks, s1 unless withItem sets another one.
type mergeRig struct {
	e       *env
	starter *fakeStarter
	heads   *fakeHeads
	gate    *fakeGate
	item    domain.ItemID
}

var (
	evidenceBacklog    = domain.Evidence{}
	evidenceInProgress = domain.Evidence{Started: true}
	evidenceInReview   = domain.Evidence{Started: true, PROpen: true}
	evidenceDone       = domain.Evidence{Started: true, PRMerged: true}
)

func newMergeRig(t *testing.T, evidence domain.Evidence, progress application.ChangeProgress) *mergeRig {
	t.Helper()
	e, reader := newProgressEnv(t)
	reader.read = func(context.Context) (application.ChangeProgress, error) { return progress, nil }
	e.facts["s1"] = evidence
	r := &mergeRig{e: e, item: "s1", starter: &fakeStarter{image: mergeImage}, heads: &fakeHeads{heads: map[string]string{
		"change/export-csv":       "c0ffee1",
		"docs/propose-export-csv": "d0c5000",
	}}}
	r.gate = &fakeGate{fakeHeads: r.heads}
	links := e.store.Links()
	e.svc.Runs, e.svc.Links, e.svc.RunItems, e.svc.MergeRecords, e.svc.BranchHeads = r.starter, links, links, links, r.heads
	e.svc.GateEvents, e.svc.GateReader = links, r.gate
	return r
}

// withItem saves the item id of susan/change, with evidence, and makes it the item of the case.
func (r *mergeRig) withItem(t *testing.T, id domain.ItemID, change string, evidence domain.Evidence) {
	t.Helper()
	r.withProjectItem(t, id, "susan", change, evidence)
}

// withProjectItem saves the item id of project/change, with evidence, and makes it the item of the case.
func (r *mergeRig) withProjectItem(t *testing.T, id domain.ItemID, project, change string, evidence domain.Evidence) {
	t.Helper()
	item, err := domain.NewItem(domain.ItemSpec{
		ID: id, Project: project, Change: change, Type: domain.Task, Title: string(id), Priority: domain.P2,
		Creator: domain.Creator{Kind: domain.Human, Name: "gregory"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := r.e.store.Items().Save(context.Background(), item); err != nil {
		t.Fatal(err)
	}
	r.e.facts[id] = evidence
	r.item = id
}

// pastMerge links a finished merge run r0 to s1 with outcome.
func (r *mergeRig) pastMerge(t *testing.T, outcome domain.MergeOutcome) {
	t.Helper()
	ctx := context.Background()
	links := r.e.store.Links()
	if err := links.Link(ctx, "r0", "s1", "r0", domain.MergeRun); err != nil {
		t.Fatal(err)
	}
	if err := links.BeginMerge(ctx, "r0", "change/export-csv", "0ld0001", "", "", 0, domain.GateEvent{}); err != nil {
		t.Fatal(err)
	}
	if _, err := links.RecordMerge(ctx, "r0", application.MergeRecord{Outcome: outcome}, domain.GateEvent{}); err != nil {
		t.Fatal(err)
	}
}

func progressWith(done, total int, accepted, archived application.Place) application.ChangeProgress {
	return application.ChangeProgress{
		Known: true, DraftingBranch: true, Accepted: accepted, Archived: archived,
		Tasks: &application.TaskCount{Done: done, Total: total}, ChangeBranch: "change/export-csv",
	}
}

// withBuildBranch makes the progress of the case name branch as the build branch found on the forge.
func (r *mergeRig) withBuildBranch(progress application.ChangeProgress, branch string) {
	progress.ChangeBranch = branch
	r.e.svc.Progress.(*fakeProgress).read = func(context.Context) (application.ChangeProgress, error) { return progress, nil }
}

// wantMerge checks that StartMerge started merge-change on branch at head, with the base ba5e001 as input and as the
// ref of its stack, and linked the run as merge with its record: the base, the image of the run and the attempt 0.
func (r *mergeRig) wantMerge(t *testing.T, view application.RunView, err error, branch, head string) {
	t.Helper()
	ctx := context.Background()
	if err != nil {
		t.Fatalf("error %v, want a merge of %s", err, branch)
	}
	if view.Run.ID != "run-7" {
		t.Errorf("run %q, want run-7", view.Run.ID)
	}
	if len(r.starter.started) != 1 {
		t.Fatalf("starts: %+v, want one", r.starter.started)
	}
	spec := r.starter.started[0]
	if spec.Workflow != "merge-change" || spec.Inputs["branch"] != branch || spec.Inputs["expected_head"] != head {
		t.Errorf("start %+v, want merge-change on %s at %s", spec, branch, head)
	}
	if spec.Inputs["base"] != "ba5e001" || spec.StackRef != "ba5e001" {
		t.Errorf("start %+v, want the input base and the StackRef ba5e001", spec)
	}
	linked, lerr := r.e.store.Links().LinksOf(ctx, r.item)
	if lerr != nil || len(linked) == 0 || linked[len(linked)-1] != (application.RunLink{Run: "run-7", Kind: domain.MergeRun}) {
		t.Errorf("links of %s: %+v (error %v), want run-7 last with kind merge", r.item, linked, lerr)
	}
	record, found, merr := r.e.store.Links().MergeOf(ctx, "run-7")
	if merr != nil || !found || record.Branch != branch || record.Head != head || record.Outcome != "" {
		t.Errorf("merge record of run-7: %+v (found %v, error %v), want %s at %s without outcome", record, found, merr, branch, head)
	}
	if record.Base != "ba5e001" || record.Image != mergeImage || record.Attempt != 0 {
		t.Errorf("merge record of run-7: %+v, want the base ba5e001, the image %s and the attempt 0", record, mergeImage)
	}
}

// wantNothingToMerge checks a NothingToMergeError for s1 and that no run started.
func (r *mergeRig) wantNothingToMerge(t *testing.T, err error) {
	t.Helper()
	nothing, ok := errors.AsType[*application.NothingToMergeError](err)
	if !ok || nothing.Item != "s1" {
		t.Errorf("error %v, want a NothingToMergeError for s1", err)
	}
	if len(r.starter.started) != 0 {
		t.Errorf("starts: %+v, want none", r.starter.started)
	}
}

// events reads the gate stream gate:susan/export-csv.
func (r *mergeRig) events(t *testing.T) []domain.GateEvent {
	t.Helper()
	events, err := r.e.store.Links().Stream(context.Background(), "gate:susan/export-csv")
	if err != nil {
		t.Fatal(err)
	}
	return events
}

// wantNoRunNoEvent checks that no run started and that gate:susan/export-csv holds no event.
func (r *mergeRig) wantNoRunNoEvent(t *testing.T) {
	t.Helper()
	if len(r.starter.started) != 0 {
		t.Errorf("starts: %+v, want none", r.starter.started)
	}
	if events := r.events(t); len(events) != 0 {
		t.Errorf("events: %+v, want none", events)
	}
}

func TestStartMerge(t *testing.T) {
	ctx := context.Background()
	none, branch, main := application.PlaceNone, application.PlaceBranch, application.PlaceMain

	t.Run("a backlog item with acceptance branch merges docs/propose-export-csv at the head of the forge", func(t *testing.T) {
		r := newMergeRig(t, evidenceBacklog, progressWith(0, 12, branch, none))

		view, err := r.e.svc.StartMerge(ctx, "s1", "gregory", true)

		r.wantMerge(t, view, err, "docs/propose-export-csv", "d0c5000")
	})

	t.Run("an in-progress item with 12 of 12 tasks done merges change/export-csv", func(t *testing.T) {
		r := newMergeRig(t, evidenceInProgress, progressWith(12, 12, main, none))

		view, err := r.e.svc.StartMerge(ctx, "s1", "gregory", true)

		r.wantMerge(t, view, err, "change/export-csv", "c0ffee1")
	})

	for _, outcome := range []domain.MergeOutcome{
		domain.MergeMainMoved, domain.MergeBranchMoved, domain.MergeForgeRefused,
		domain.MergeConflict, domain.MergeTestsFailed, domain.MergeRunFailed,
	} {
		t.Run("an in-review item with 12 of 12 tasks done merges change/export-csv after a last merge "+string(outcome), func(t *testing.T) {
			r := newMergeRig(t, evidenceInReview, progressWith(12, 12, main, none))
			r.pastMerge(t, outcome)

			view, err := r.e.svc.StartMerge(ctx, "s1", "gregory", true)

			r.wantMerge(t, view, err, "change/export-csv", "c0ffee1")
		})
	}

	t.Run("an in-review item with 12 of 12 tasks done and no merge link merges change/export-csv", func(t *testing.T) {
		r := newMergeRig(t, evidenceInReview, progressWith(12, 12, main, none))

		view, err := r.e.svc.StartMerge(ctx, "s1", "gregory", true)

		r.wantMerge(t, view, err, "change/export-csv", "c0ffee1")
	})

	t.Run("an in-review item with 11 of 12 tasks done and a last merge main_moved has nothing to merge", func(t *testing.T) {
		r := newMergeRig(t, evidenceInReview, progressWith(11, 12, main, none))
		r.pastMerge(t, domain.MergeMainMoved)

		_, err := r.e.svc.StartMerge(ctx, "s1", "gregory", true)

		r.wantNothingToMerge(t, err)
	})

	t.Run("an in-review item with 12 of 12 tasks done whose change/export-csv the forge does not list has nothing to merge", func(t *testing.T) {
		r := newMergeRig(t, evidenceInReview, progressWith(12, 12, main, none))
		delete(r.heads.heads, "change/export-csv")

		_, err := r.e.svc.StartMerge(ctx, "s1", "gregory", true)

		r.wantNothingToMerge(t, err)
	})

	t.Run("a done item with archive branch merges docs/propose-export-csv", func(t *testing.T) {
		r := newMergeRig(t, evidenceDone, progressWith(12, 12, main, branch))

		view, err := r.e.svc.StartMerge(ctx, "s1", "gregory", true)

		r.wantMerge(t, view, err, "docs/propose-export-csv", "d0c5000")
	})

	t.Run("a done item with archive main has nothing to merge", func(t *testing.T) {
		r := newMergeRig(t, evidenceDone, progressWith(12, 12, main, main))

		_, err := r.e.svc.StartMerge(ctx, "s1", "gregory", true)

		r.wantNothingToMerge(t, err)
	})

	t.Run("a done item with archive branch whose docs/propose-export-csv the forge does not list has nothing to merge", func(t *testing.T) {
		r := newMergeRig(t, evidenceDone, progressWith(12, 12, main, branch))
		delete(r.heads.heads, "docs/propose-export-csv")

		_, err := r.e.svc.StartMerge(ctx, "s1", "gregory", true)

		r.wantNothingToMerge(t, err)
	})

	t.Run("an in-progress item of fix-login with 12 of 12 tasks done whose progress names fix/login merges fix/login", func(t *testing.T) {
		r := newMergeRig(t, evidenceInProgress, progressWith(12, 12, main, none))
		r.withItem(t, "s3", "fix-login", evidenceInProgress)
		r.withBuildBranch(progressWith(12, 12, main, none), "fix/login")
		r.heads.heads["fix/login"] = "f1x0001"

		view, err := r.e.svc.StartMerge(ctx, "s3", "gregory", true)

		r.wantMerge(t, view, err, "fix/login", "f1x0001")
	})

	t.Run("a forge error on the head of change/export-csv gives a ForgeUnavailableError and starts no run", func(t *testing.T) {
		r := newMergeRig(t, evidenceInProgress, progressWith(12, 12, main, none))
		r.heads.errs = map[string]error{"change/export-csv": errors.New("forge unreachable")}

		_, err := r.e.svc.StartMerge(ctx, "s1", "gregory", true)

		if _, ok := errors.AsType[*application.ForgeUnavailableError](err); !ok {
			t.Errorf("error %v, want a ForgeUnavailableError", err)
		}
		if len(r.starter.started) != 0 {
			t.Errorf("starts: %+v, want none", r.starter.started)
		}
	})

	t.Run("an in-progress item of export-csv with 12 of 12 tasks done and no build branch in its progress has nothing to merge", func(t *testing.T) {
		r := newMergeRig(t, evidenceInProgress, progressWith(12, 12, main, none))
		r.withBuildBranch(progressWith(12, 12, main, none), "")

		_, err := r.e.svc.StartMerge(ctx, "s1", "gregory", true)

		r.wantNothingToMerge(t, err)
	})

	t.Run("an active last run gives a RunActiveError and starts no run", func(t *testing.T) {
		r := newMergeRig(t, evidenceInReview, progressWith(12, 12, main, none))
		r.pastMerge(t, domain.MergeMainMoved)
		r.e.svc.Activity = &fakeActivity{active: true}

		_, err := r.e.svc.StartMerge(ctx, "s1", "gregory", true)

		active, ok := errors.AsType[*application.RunActiveError](err)
		if !ok || active.Item != "s1" || active.Run != "r0" {
			t.Errorf("error %v, want a RunActiveError for s1 and r0", err)
		}
		if len(r.starter.started) != 0 {
			t.Errorf("starts: %+v, want none", r.starter.started)
		}
	})
}

func TestStartMergeGate(t *testing.T) {
	ctx := context.Background()
	none, main := application.PlaceNone, application.PlaceMain

	t.Run("the run gets the base as input and as StackRef, and the link the image of the run and the attempt 0", func(t *testing.T) {
		r := newMergeRig(t, evidenceInProgress, progressWith(12, 12, main, none))

		view, err := r.e.svc.StartMerge(ctx, "s1", "gregory", true)

		r.wantMerge(t, view, err, "change/export-csv", "c0ffee1")
	})

	t.Run("an in-progress item with every task done and an open pull request starts on change/export-csv", func(t *testing.T) {
		r := newMergeRig(t, domain.Evidence{Started: true, PROpen: true}, progressWith(12, 12, main, none))

		view, err := r.e.svc.StartMerge(ctx, "s1", "gregory", true)

		r.wantMerge(t, view, err, "change/export-csv", "c0ffee1")
	})

	t.Run("an in-progress item whose progress names the build branch feat/export-csv starts on feat/export-csv", func(t *testing.T) {
		r := newMergeRig(t, evidenceInProgress, progressWith(12, 12, main, none))
		r.withBuildBranch(progressWith(12, 12, main, none), "feat/export-csv")
		r.heads.heads["feat/export-csv"] = "fea7001"

		view, err := r.e.svc.StartMerge(ctx, "s1", "gregory", true)

		r.wantMerge(t, view, err, "feat/export-csv", "fea7001")
	})

	t.Run("a backlog item of a gated project with acceptance none and its drafting branch starts on docs/propose-export-csv", func(t *testing.T) {
		r := newMergeRig(t, evidenceBacklog, progressWith(0, 12, none, none))
		r.e.svc.Gated = func(project string) bool { return project == "susan" }
		r.e.svc.Settings.Acceptors = []string{"gregory"}

		view, err := r.e.svc.StartMerge(ctx, "s1", "gregory", true)

		r.wantMerge(t, view, err, "docs/propose-export-csv", "d0c5000")
	})

	t.Run("a repository without default branch has nothing to merge", func(t *testing.T) {
		r := newMergeRig(t, evidenceInProgress, progressWith(12, 12, main, none))
		r.gate.defaultErr = &application.DefaultBranchMissingError{Repository: "heysusan/susan-dev"}

		_, err := r.e.svc.StartMerge(ctx, "s1", "gregory", true)

		r.wantNothingToMerge(t, err)
	})

	// tooling
	t.Run("a changed tooling path gives a ToolingChangedError, no run and a verification_refused event with the code and the path", func(t *testing.T) {
		r := newMergeRig(t, evidenceInProgress, progressWith(12, 12, main, none))
		r.gate.tooling = []string{".awf/workflows/merge-change.yaml"}

		_, err := r.e.svc.StartMerge(ctx, "s1", "gregory", true)

		changed, ok := errors.AsType[*application.ToolingChangedError](err)
		if !ok || !slices.Equal(changed.Paths, []string{".awf/workflows/merge-change.yaml"}) {
			t.Errorf("error %v, want a ToolingChangedError naming .awf/workflows/merge-change.yaml", err)
		}
		if !slices.Equal(r.gate.toolingAsked, []string{"susan@c0ffee1..ba5e001"}) {
			t.Errorf("tooling read: %v, want susan@c0ffee1..ba5e001", r.gate.toolingAsked)
		}
		if len(r.starter.started) != 0 {
			t.Errorf("starts: %+v, want none", r.starter.started)
		}
		events := r.events(t)
		if len(events) != 1 || events[0].Type != domain.VerificationRefused || events[0].Code != "tooling_changed" ||
			!slices.Equal(events[0].Paths, []string{".awf/workflows/merge-change.yaml"}) {
			t.Errorf("events: %+v, want one verification_refused with tooling_changed and the path", events)
		}
	})

	t.Run("the start appends verification_requested with the run, the branch, the head, the base, the image and the author", func(t *testing.T) {
		r := newMergeRig(t, evidenceInProgress, progressWith(12, 12, main, none))

		if _, err := r.e.svc.StartMerge(ctx, "s1", "gregory", true); err != nil {
			t.Fatalf("error %v, want a start", err)
		}

		events := r.events(t)
		want := domain.GateEvent{
			Stream: "gate:susan/export-csv", Version: 1, Type: domain.VerificationRequested, Run: "run-7",
			Branch: "change/export-csv", Commit: "c0ffee1", Base: "ba5e001", Image: mergeImage, Author: "gregory",
		}
		if len(events) != 1 {
			t.Fatalf("events: %+v, want one verification_requested", events)
		}
		got := events[0]
		got.At = time.Time{}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("event %+v, want %+v", got, want)
		}
	})

	t.Run("an item whose project reference is heysusan/susan-dev appends to gate:susan/export-csv", func(t *testing.T) {
		r := newMergeRig(t, evidenceInProgress, progressWith(12, 12, main, none))
		r.withProjectItem(t, "s4", "heysusan/susan-dev", "export-csv", evidenceInProgress)
		r.e.svc.ProjectName = func(ref string) string {
			if ref == "heysusan/susan-dev" {
				return "susan"
			}
			return ref
		}

		if _, err := r.e.svc.StartMerge(ctx, "s4", "gregory", true); err != nil {
			t.Fatalf("error %v, want a start", err)
		}

		events := r.events(t)
		if len(events) != 1 || events[0].Type != domain.VerificationRequested {
			t.Errorf("events of gate:susan/export-csv: %+v, want one verification_requested", events)
		}
	})
}

func TestStartMergeAcceptor(t *testing.T) {
	ctx := context.Background()
	none, main := application.PlaceNone, application.PlaceMain
	gatedRig := func(t *testing.T, sso bool) *mergeRig {
		r := newMergeRig(t, evidenceInProgress, progressWith(12, 12, main, none))
		r.e.svc.Gated = func(project string) bool { return project == "susan" }
		r.e.svc.Settings.Acceptors = []string{"alice"}
		r.e.svc.Settings.SSO = sso
		return r
	}

	for _, c := range []struct {
		name   string
		author string
		sso    bool
	}{
		{"on a gated project, bob not listed gives a NotAnAcceptorError, no run and no event", "bob", false},
		{"on a gated project, local with SSO on gives a NotAnAcceptorError, no run and no event", "local", true},
	} {
		t.Run(c.name, func(t *testing.T) {
			r := gatedRig(t, c.sso)

			_, err := r.e.svc.StartMerge(ctx, "s1", c.author, true)

			if _, ok := errors.AsType[*application.NotAnAcceptorError](err); !ok {
				t.Errorf("error %v, want a NotAnAcceptorError", err)
			}
			r.wantNoRunNoEvent(t)
		})
	}

	for _, c := range []struct {
		name   string
		author string
		sso    bool
	}{
		{"on a gated project, alice listed starts the run", "alice", true},
		{"on a gated project, local with SSO off starts the run", "local", false},
	} {
		t.Run(c.name, func(t *testing.T) {
			r := gatedRig(t, c.sso)

			view, err := r.e.svc.StartMerge(ctx, "s1", c.author, true)

			r.wantMerge(t, view, err, "change/export-csv", "c0ffee1")
		})
	}

	t.Run("on a gated project, a request with no author gives an AuthorMissingError, no run and no event", func(t *testing.T) {
		r := gatedRig(t, true)

		_, err := r.e.svc.StartMerge(ctx, "s1", "", false)

		if _, ok := errors.AsType[*application.AuthorMissingError](err); !ok {
			t.Errorf("error %v, want an AuthorMissingError", err)
		}
		r.wantNoRunNoEvent(t)
	})

	t.Run("on a project that is not gated, bob starts the run", func(t *testing.T) {
		r := newMergeRig(t, evidenceInProgress, progressWith(12, 12, main, none))
		r.e.svc.Gated = func(string) bool { return false }
		r.e.svc.Settings.Acceptors = []string{"alice"}

		view, err := r.e.svc.StartMerge(ctx, "s1", "bob", true)

		r.wantMerge(t, view, err, "change/export-csv", "c0ffee1")
	})
}

func TestStartMergeNotConfigured(t *testing.T) {
	ctx := context.Background()
	for _, c := range []struct {
		name  string
		unset func(*application.Service)
		port  string
	}{
		{"a nil GateEvents gives a NotConfiguredError and starts no run", func(s *application.Service) { s.GateEvents = nil }, "GateEvents"},
		{"a nil GateReader gives a NotConfiguredError and starts no run", func(s *application.Service) { s.GateReader = nil }, "GateReader"},
	} {
		t.Run(c.name, func(t *testing.T) {
			r := newMergeRig(t, evidenceInProgress, progressWith(12, 12, application.PlaceMain, application.PlaceNone))
			c.unset(r.e.svc)

			_, err := r.e.svc.StartMerge(ctx, "s1", "gregory", true)

			missing, ok := errors.AsType[*application.NotConfiguredError](err)
			if !ok || missing.Port != c.port {
				t.Errorf("error %v, want a NotConfiguredError for %s", err, c.port)
			}
			if len(r.starter.started) != 0 {
				t.Errorf("starts: %+v, want none", r.starter.started)
			}
		})
	}
}

func TestLastMerge(t *testing.T) {
	ctx := context.Background()

	t.Run("the view of an item carries the record of its last merge link", func(t *testing.T) {
		r := newMergeRig(t, evidenceInReview, progressWith(12, 12, application.PlaceMain, application.PlaceNone))
		r.pastMerge(t, domain.MergeMainMoved)
		links := r.e.store.Links()
		if err := links.Link(ctx, "r1", "s1", "r1", domain.MergeRun); err != nil {
			t.Fatal(err)
		}
		if err := links.BeginMerge(ctx, "r1", "change/export-csv", "c0ffee1", "", "", 0, domain.GateEvent{}); err != nil {
			t.Fatal(err)
		}
		if _, err := links.RecordMerge(ctx, "r1", application.MergeRecord{Outcome: domain.MergeConflict}, domain.GateEvent{}); err != nil {
			t.Fatal(err)
		}
		if err := links.Link(ctx, "r2", "s1", "r2", domain.WorkRun); err != nil {
			t.Fatal(err)
		}

		v, _, err := r.e.svc.GetItem(ctx, "s1")

		if err != nil || v.LastMerge == nil {
			t.Fatalf("last merge %+v, error %v, want the record of r1", v.LastMerge, err)
		}
		if v.LastMerge.Run != "r1" || v.LastMerge.Branch != "change/export-csv" || v.LastMerge.Outcome != domain.MergeConflict {
			t.Errorf("last merge %+v, want r1 on change/export-csv with conflict", v.LastMerge)
		}
	})

	t.Run("the view of an item without merge link carries no last merge", func(t *testing.T) {
		r := newMergeRig(t, evidenceInReview, progressWith(12, 12, application.PlaceMain, application.PlaceNone))

		v, _, err := r.e.svc.GetItem(ctx, "s1")

		if err != nil || v.LastMerge != nil {
			t.Errorf("last merge %+v, error %v, want nil", v.LastMerge, err)
		}
	})
}

// stateAnswer is one answer of fakeMergeRequests.State.
type stateAnswer struct {
	merged bool
	commit string
	err    error
}

// fakeMergeRequests is a MergeRequests whose State gives states in order, the last one repeating (not merged when
// empty), whose Open gives the merge request 17, and whose MergeAt gives mergeErr or merges at the commit it receives.
// calls records each call.
type fakeMergeRequests struct {
	states   []stateAnswer
	mergeErr error
	calls    []string
}

func (f *fakeMergeRequests) State(_ context.Context, project, branch, commit string) (bool, string, error) {
	f.calls = append(f.calls, "state "+project+" "+branch+" "+commit)
	if len(f.states) == 0 {
		return false, "", nil
	}
	a := f.states[0]
	if len(f.states) > 1 {
		f.states = f.states[1:]
	}
	return a.merged, a.commit, a.err
}

func (f *fakeMergeRequests) Open(_ context.Context, project, branch string) (int, error) {
	f.calls = append(f.calls, "open "+project+" "+branch)
	return 17, nil
}

func (f *fakeMergeRequests) MergeAt(_ context.Context, project string, number int, commit string) (string, error) {
	f.calls = append(f.calls, "merge "+project+" "+strconv.Itoa(number)+" "+commit)
	if f.mergeErr != nil {
		return "", f.mergeErr
	}
	return commit, nil
}

// newFinishRig links the merge run r1 to s1, on change/export-csv at c0ffee1 on the base ba5e001 with the image
// mergeImage and the attempt 0, without outcome, with a fake MergeRequests. The forge reads change/export-csv at m1, the
// commit a run pushes.
func newFinishRig(t *testing.T) (*mergeRig, *fakeMergeRequests) {
	t.Helper()
	return newFinishRigOn(t, "ba5e001", 0)
}

// newFinishRigOn is newFinishRig with the base and the attempt of the link r1.
func newFinishRigOn(t *testing.T, base string, attempt int) (*mergeRig, *fakeMergeRequests) {
	t.Helper()
	ctx := context.Background()
	r := newMergeRig(t, evidenceInReview, progressWith(12, 12, application.PlaceMain, application.PlaceNone))
	r.heads.heads["change/export-csv"] = "m1"
	links := r.e.store.Links()
	if err := links.Link(ctx, "r1", "s1", "r1", domain.MergeRun); err != nil {
		t.Fatal(err)
	}
	requested := domain.GateEvent{
		Stream: "gate:susan/export-csv", Type: domain.VerificationRequested, Run: "r1", Branch: "change/export-csv",
		Commit: "c0ffee1", Base: base, Image: mergeImage, Author: "gregory",
	}
	if err := links.BeginMerge(ctx, "r1", "change/export-csv", "c0ffee1", base, mergeImage, attempt, requested); err != nil {
		t.Fatal(err)
	}
	port := &fakeMergeRequests{}
	r.e.svc.MergeRequests = port
	return r, port
}

// verifiedAt records r1 as verified at commit, with its verification_passed event, as a previous follow-up did.
func (r *mergeRig) verifiedAt(t *testing.T, commit string) {
	t.Helper()
	passed := domain.GateEvent{
		Stream: "gate:susan/export-csv", Type: domain.VerificationPassed, Run: "r1", Branch: "change/export-csv",
		Commit: commit, Base: "ba5e001", Image: mergeImage,
	}
	recorded, err := r.e.store.Links().RecordMerge(context.Background(), "r1",
		application.MergeRecord{Outcome: domain.MergeVerified, Commit: commit}, passed)
	if err != nil || !recorded {
		t.Fatalf("record verified at %s: recorded %v, error %v", commit, recorded, err)
	}
}

// types lists the types of events.
func types(events []domain.GateEvent) []domain.GateEventType {
	out := make([]domain.GateEventType, 0, len(events))
	for _, e := range events {
		out = append(out, e.Type)
	}
	return out
}

// countOf counts the events of type kind.
func countOf(events []domain.GateEvent, kind domain.GateEventType) int {
	n := 0
	for _, e := range events {
		if e.Type == kind {
			n++
		}
	}
	return n
}

// lastEvent is the last event of gate:susan/export-csv.
func (r *mergeRig) lastEvent(t *testing.T) domain.GateEvent {
	t.Helper()
	events := r.events(t)
	if len(events) == 0 {
		t.Fatal("events: none, want at least one")
	}
	return events[len(events)-1]
}

// countingEvents is a GateEvents that counts the reads of a stream.
type countingEvents struct {
	application.GateEvents
	reads int
}

func (c *countingEvents) Stream(ctx context.Context, stream string) ([]domain.GateEvent, error) {
	c.reads++
	return c.GateEvents.Stream(ctx, stream)
}

// recordOf is the merge record of r1.
func (r *mergeRig) recordOf(t *testing.T) application.MergeRecord {
	t.Helper()
	record, found, err := r.e.store.Links().MergeOf(context.Background(), "r1")
	if err != nil || !found {
		t.Fatalf("merge record of r1: found %v, error %v", found, err)
	}
	return record
}

func wantCalls(t *testing.T, port *fakeMergeRequests, want ...string) {
	t.Helper()
	if !slices.Equal(port.calls, want) {
		t.Errorf("port calls %q, want %q", port.calls, want)
	}
}

func TestFinishMerge(t *testing.T) {
	ctx := context.Background()
	completed := func(push, commit string) application.MergeRunEnd {
		return application.MergeRunEnd{State: "completed", PushStatus: push, PushCommit: commit}
	}

	t.Run("a completed run that pushed m1 merges at m1 and records merged", func(t *testing.T) {
		r, port := newFinishRig(t)

		err := r.e.svc.FinishMerge(ctx, "r1", completed("pushed", "m1"))

		if err != nil {
			t.Fatalf("error %v, want none", err)
		}
		wantCalls(t, port, "state susan change/export-csv m1", "open susan change/export-csv", "merge susan 17 m1")
		if got := r.recordOf(t); got.Outcome != domain.MergeMerged || got.PullRequest != 17 || got.Commit != "m1" {
			t.Errorf("record %+v, want merged by 17 at m1", got)
		}
	})

	t.Run("a completed run with push unchanged merges at the commit of the push report", func(t *testing.T) {
		r, port := newFinishRig(t)

		err := r.e.svc.FinishMerge(ctx, "r1", completed("unchanged", "m1"))

		if err != nil {
			t.Fatalf("error %v, want none", err)
		}
		wantCalls(t, port, "state susan change/export-csv m1", "open susan change/export-csv", "merge susan 17 m1")
		if got := r.recordOf(t); got.Outcome != domain.MergeMerged || got.Commit != "m1" {
			t.Errorf("record %+v, want merged at m1", got)
		}
	})

	t.Run("a tested commit already on the default branch records merged with no Open", func(t *testing.T) {
		r, port := newFinishRig(t)
		port.states = []stateAnswer{{merged: true, commit: "m1"}}

		err := r.e.svc.FinishMerge(ctx, "r1", completed("pushed", "m1"))

		if err != nil {
			t.Fatalf("error %v, want none", err)
		}
		wantCalls(t, port, "state susan change/export-csv m1")
		if got := r.recordOf(t); got.Outcome != domain.MergeMerged || got.PullRequest != 0 || got.Commit != "m1" {
			t.Errorf("record %+v, want merged at m1 without pull request", got)
		}
	})

	for _, tc := range []struct {
		name    string
		err     error
		outcome domain.MergeOutcome
		status  int
	}{
		{"a MainMovedError from MergeAt records main_moved", &application.MainMovedError{}, domain.MergeMainMoved, 0},
		{"a BranchMovedError from MergeAt records branch_moved", &application.BranchMovedError{}, domain.MergeBranchMoved, 0},
		{"a MergeRefusedError forge_refused 405 from MergeAt records forge_refused with 405",
			&application.MergeRefusedError{Code: "forge_refused", Status: 405}, domain.MergeForgeRefused, 405},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, port := newFinishRig(t)
			port.mergeErr = tc.err

			err := r.e.svc.FinishMerge(ctx, "r1", completed("pushed", "m1"))

			if err != nil {
				t.Fatalf("error %v, want none", err)
			}
			wantCalls(t, port, "state susan change/export-csv m1", "open susan change/export-csv", "merge susan 17 m1",
				"state susan change/export-csv m1")
			if got := r.recordOf(t); got.Outcome != tc.outcome || got.ForgeStatus != tc.status {
				t.Errorf("record %+v, want %s with forge status %d", got, tc.outcome, tc.status)
			}
		})
	}

	for step, outcome := range map[string]domain.MergeOutcome{
		"head": domain.MergeBranchMoved, "merge": domain.MergeConflict, "test": domain.MergeTestsFailed,
	} {
		t.Run("a failed step "+step+" records "+string(outcome)+" with no port call", func(t *testing.T) {
			r, port := newFinishRig(t)

			err := r.e.svc.FinishMerge(ctx, "r1", application.MergeRunEnd{State: "failed", FailedStep: step})

			if err != nil {
				t.Fatalf("error %v, want none", err)
			}
			wantCalls(t, port)
			if got := r.recordOf(t); got.Outcome != outcome {
				t.Errorf("record %+v, want %s", got, outcome)
			}
		})
	}

	t.Run("a completed run with push unchanged and a failed step test records tests_failed with no port call", func(t *testing.T) {
		r, port := newFinishRig(t)
		end := completed("unchanged", "")
		end.FailedStep = "test"

		err := r.e.svc.FinishMerge(ctx, "r1", end)

		if err != nil {
			t.Fatalf("error %v, want none", err)
		}
		wantCalls(t, port)
		if got := r.recordOf(t); got.Outcome != domain.MergeTestsFailed {
			t.Errorf("record %+v, want tests_failed", got)
		}
	})

	t.Run("a refused MergeAt while the second State reads merged records merged", func(t *testing.T) {
		r, port := newFinishRig(t)
		port.states = []stateAnswer{{}, {merged: true, commit: "m1"}}
		port.mergeErr = &application.MainMovedError{}

		err := r.e.svc.FinishMerge(ctx, "r1", completed("pushed", "m1"))

		if err != nil {
			t.Fatalf("error %v, want none", err)
		}
		if got := r.recordOf(t); got.Outcome != domain.MergeMerged || got.Commit != "m1" {
			t.Errorf("record %+v, want merged at m1", got)
		}
	})

	t.Run("a push default_branch records run_failed with no port call", func(t *testing.T) {
		r, port := newFinishRig(t)

		err := r.e.svc.FinishMerge(ctx, "r1", completed("default_branch", "m1"))

		if err != nil {
			t.Fatalf("error %v, want none", err)
		}
		wantCalls(t, port)
		if got := r.recordOf(t); got.Outcome != domain.MergeRunFailed {
			t.Errorf("record %+v, want run_failed", got)
		}
	})

	t.Run("a MergePendingError from MergeAt leaves verified and returns the error", func(t *testing.T) {
		r, port := newFinishRig(t)
		port.mergeErr = &application.MergePendingError{Project: "susan", Number: 17}

		err := r.e.svc.FinishMerge(ctx, "r1", completed("pushed", "m1"))

		if _, ok := errors.AsType[*application.MergePendingError](err); !ok {
			t.Errorf("error %v, want a MergePendingError", err)
		}
		if got := r.recordOf(t); got.Outcome != domain.MergeVerified {
			t.Errorf("record %+v, want verified", got)
		}
	})

	t.Run("an OperatorUnreachableError at the advance leaves verified and returns the error", func(t *testing.T) {
		r, port := newFinishRig(t)
		port.states = []stateAnswer{{err: &application.OperatorUnreachableError{Run: "r1"}}}

		err := r.e.svc.FinishMerge(ctx, "r1", completed("pushed", "m1"))

		if _, ok := errors.AsType[*application.OperatorUnreachableError](err); !ok {
			t.Errorf("error %v, want an OperatorUnreachableError", err)
		}
		if got := r.recordOf(t); got.Outcome != domain.MergeVerified {
			t.Errorf("record %+v, want verified", got)
		}
	})
}

// completedRun is the end of a completed merge run with the push status push at commit.
func completedRun(push, commit string) application.MergeRunEnd {
	return application.MergeRunEnd{State: "completed", PushStatus: push, PushCommit: commit}
}

func TestFinishMergeVerified(t *testing.T) {
	ctx := context.Background()

	t.Run("pushed m1 with the branch at m1 on the forge records verified, then merged, with verification_passed then main_advanced", func(t *testing.T) {
		r, port := newFinishRig(t)

		err := r.e.svc.FinishMerge(ctx, "r1", completedRun("pushed", "m1"))

		if err != nil {
			t.Fatalf("error %v, want none", err)
		}
		if !slices.Equal(r.heads.asked, []string{"susan/change/export-csv"}) {
			t.Errorf("heads read: %v, want susan/change/export-csv", r.heads.asked)
		}
		wantCalls(t, port, "state susan change/export-csv m1", "open susan change/export-csv", "merge susan 17 m1")
		if got := r.recordOf(t); got.Outcome != domain.MergeMerged || got.Commit != "m1" {
			t.Errorf("record %+v, want merged at m1", got)
		}
		events := r.events(t)
		want := []domain.GateEventType{domain.VerificationRequested, domain.VerificationPassed, domain.MainAdvanced}
		if !slices.Equal(types(events), want) {
			t.Fatalf("events %v, want %v", types(events), want)
		}
		passed := events[1]
		if passed.Run != "r1" || passed.Commit != "m1" || passed.Image != mergeImage || passed.Stream != "gate:susan/export-csv" {
			t.Errorf("verification_passed %+v, want r1 at m1 with the image %s recorded by BeginMerge", passed, mergeImage)
		}
	})

	t.Run("unchanged at m1 with the branch at m1 records verified at m1", func(t *testing.T) {
		r, port := newFinishRig(t)
		port.mergeErr = &application.MergePendingError{Project: "susan", Number: 17}

		_ = r.e.svc.FinishMerge(ctx, "r1", completedRun("unchanged", "m1"))

		if got := r.recordOf(t); got.Outcome != domain.MergeVerified || got.Commit != "m1" {
			t.Errorf("record %+v, want verified at m1", got)
		}
		if n := countOf(r.events(t), domain.VerificationPassed); n != 1 {
			t.Errorf("verification_passed events: %d, want 1", n)
		}
	})
}

func TestFinishMergeIntegrity(t *testing.T) {
	ctx := context.Background()

	for _, c := range []struct {
		name string
		set  func(*mergeRig)
	}{
		{"pushed m1 with the branch at m2 records run_failed with the cause branch_head and no MergeAt",
			func(r *mergeRig) { r.heads.heads["change/export-csv"] = "m2" }},
		{"pushed m1 with the branch not found records run_failed with the cause branch_head and no MergeAt",
			func(r *mergeRig) { delete(r.heads.heads, "change/export-csv") }},
	} {
		t.Run(c.name, func(t *testing.T) {
			r, port := newFinishRig(t)
			c.set(r)

			err := r.e.svc.FinishMerge(ctx, "r1", completedRun("pushed", "m1"))

			if err != nil {
				t.Fatalf("error %v, want none", err)
			}
			wantCalls(t, port)
			if got := r.recordOf(t); got.Outcome != domain.MergeRunFailed {
				t.Errorf("record %+v, want run_failed", got)
			}
			if last := r.lastEvent(t); last.Type != domain.VerificationFailed || last.Cause != "branch_head" {
				t.Errorf("last event %+v, want verification_failed with the cause branch_head", last)
			}
		})
	}

	t.Run("push failed with tree_mismatch records run_failed with the cause tree_mismatch", func(t *testing.T) {
		r, port := newFinishRig(t)
		end := application.MergeRunEnd{State: "completed", PushStatus: "failed", PushMessage: "tree_mismatch: 4b8d1e0 != 9c2f7a1"}

		err := r.e.svc.FinishMerge(ctx, "r1", end)

		if err != nil {
			t.Fatalf("error %v, want none", err)
		}
		wantCalls(t, port)
		if got := r.recordOf(t); got.Outcome != domain.MergeRunFailed {
			t.Errorf("record %+v, want run_failed", got)
		}
		if last := r.lastEvent(t); last.Type != domain.VerificationFailed || last.Cause != "tree_mismatch" {
			t.Errorf("last event %+v, want verification_failed with the cause tree_mismatch", last)
		}
	})

	t.Run("a link with an empty Base records run_failed and no MergeAt", func(t *testing.T) {
		r, port := newFinishRigOn(t, "", 0)

		err := r.e.svc.FinishMerge(ctx, "r1", completedRun("pushed", "m1"))

		if err != nil {
			t.Fatalf("error %v, want none", err)
		}
		wantCalls(t, port)
		if got := r.recordOf(t); got.Outcome != domain.MergeRunFailed {
			t.Errorf("record %+v, want run_failed", got)
		}
		if last := r.lastEvent(t); last.Type != domain.VerificationFailed {
			t.Errorf("last event %+v, want verification_failed", last)
		}
	})
}

// wantRefusedNoRun checks that no run started, that r1 keeps outcome, and that the last event is verification_refused with
// code.
func (r *mergeRig) wantRefusedNoRun(t *testing.T, outcome domain.MergeOutcome, code string) {
	t.Helper()
	if len(r.starter.started) != 0 {
		t.Errorf("starts: %+v, want none", r.starter.started)
	}
	if got := r.recordOf(t); got.Outcome != outcome {
		t.Errorf("record %+v, want %s", got, outcome)
	}
	if last := r.lastEvent(t); last.Type != domain.VerificationRefused || last.Code != code {
		t.Errorf("last event %+v, want verification_refused with %s", last, code)
	}
}

func TestAdvanceMainMoved(t *testing.T) {
	ctx := context.Background()

	t.Run("a MainMovedError on a link at attempt 0 records main_moved and starts a run at m1 on the new base, attempt 1, code main_moved", func(t *testing.T) {
		r, port := newFinishRig(t)
		port.mergeErr = &application.MainMovedError{}
		r.gate.base = "ba5e002"

		err := r.e.svc.FinishMerge(ctx, "r1", completedRun("pushed", "m1"))

		if err != nil {
			t.Fatalf("error %v, want none", err)
		}
		if got := r.recordOf(t); got.Outcome != domain.MergeMainMoved {
			t.Errorf("record %+v, want main_moved", got)
		}
		if len(r.starter.started) != 1 {
			t.Fatalf("starts: %+v, want one", r.starter.started)
		}
		spec := r.starter.started[0]
		if spec.Workflow != "merge-change" || spec.Inputs["branch"] != "change/export-csv" || spec.Inputs["expected_head"] != "m1" ||
			spec.Inputs["base"] != "ba5e002" || spec.StackRef != "ba5e002" {
			t.Errorf("start %+v, want merge-change on change/export-csv at m1 on the base ba5e002", spec)
		}
		record, found, merr := r.e.store.Links().MergeOf(ctx, "run-7")
		if merr != nil || !found || record.Attempt != 1 || record.Head != "m1" || record.Base != "ba5e002" {
			t.Errorf("merge record of run-7: %+v (found %v, error %v), want m1 on ba5e002 at the attempt 1", record, found, merr)
		}
		events := r.events(t)
		want := []domain.GateEventType{
			domain.VerificationRequested, domain.VerificationPassed, domain.MainMoved, domain.VerificationRequested,
		}
		if !slices.Equal(types(events), want) {
			t.Fatalf("events %v, want %v", types(events), want)
		}
		again := events[3]
		if again.Run != "run-7" || again.Author != "" || again.Code != "main_moved" || again.Commit != "m1" || again.Base != "ba5e002" {
			t.Errorf("verification_requested %+v, want run-7 at m1 on ba5e002, no author, the code main_moved", again)
		}
	})

	t.Run("a MainMovedError then a changed tooling path gives no run, keeps main_moved, and ends on verification_refused tooling_changed", func(t *testing.T) {
		r, port := newFinishRig(t)
		port.mergeErr = &application.MainMovedError{}
		r.gate.tooling = []string{".awf/workflows/merge-change.yaml"}

		err := r.e.svc.FinishMerge(ctx, "r1", completedRun("pushed", "m1"))

		if err != nil {
			t.Fatalf("error %v, want none", err)
		}
		r.wantRefusedNoRun(t, domain.MergeMainMoved, "tooling_changed")
	})

	for _, c := range []struct {
		name string
		set  func(*mergeRig)
	}{
		{"a MainMovedError on a link verified at m1 while the branch reads m2 gives no run and verification_refused branch_moved",
			func(r *mergeRig) { r.heads.heads["change/export-csv"] = "m2" }},
		{"a MainMovedError on a link verified at m1 while the branch is not found gives no run and verification_refused branch_moved",
			func(r *mergeRig) { delete(r.heads.heads, "change/export-csv") }},
	} {
		t.Run(c.name, func(t *testing.T) {
			r, port := newFinishRig(t)
			r.verifiedAt(t, "m1")
			c.set(r)
			port.mergeErr = &application.MainMovedError{}

			err := r.e.svc.FinishMerge(ctx, "r1", completedRun("pushed", "m1"))

			if err != nil {
				t.Fatalf("error %v, want none", err)
			}
			r.wantRefusedNoRun(t, domain.MergeMainMoved, "branch_moved")
		})
	}

	t.Run("a MainMovedError on a link at attempt 3 gives verification_refused reverification_limit, no run, and no read of the stream", func(t *testing.T) {
		r, port := newFinishRigOn(t, "ba5e001", 3)
		counting := &countingEvents{GateEvents: r.e.svc.GateEvents}
		r.e.svc.GateEvents = counting
		port.mergeErr = &application.MainMovedError{}

		err := r.e.svc.FinishMerge(ctx, "r1", completedRun("pushed", "m1"))

		if err != nil {
			t.Fatalf("error %v, want none", err)
		}
		r.wantRefusedNoRun(t, domain.MergeMainMoved, "reverification_limit")
		if counting.reads != 0 {
			t.Errorf("stream reads: %d, want none", counting.reads)
		}
	})
}

func TestAdvanceDeferred(t *testing.T) {
	ctx := context.Background()

	for _, c := range []struct {
		name string
		err  error
		is   func(error) bool
	}{
		{"a ForgeUnavailableError leaves verified, returns the error, and a second FinishMerge merges with no head read",
			&application.ForgeUnavailableError{Repository: "heysusan/susan-dev"},
			func(err error) bool { _, ok := errors.AsType[*application.ForgeUnavailableError](err); return ok }},
		{"a MergePendingError leaves verified, returns the error, and a second FinishMerge merges with no head read",
			&application.MergePendingError{Project: "susan", Number: 17},
			func(err error) bool { _, ok := errors.AsType[*application.MergePendingError](err); return ok }},
		{"a GateNotConfiguredError leaves verified, returns the error, and a second FinishMerge merges with no head read",
			&application.GateNotConfiguredError{},
			func(err error) bool { _, ok := errors.AsType[*application.GateNotConfiguredError](err); return ok }},
	} {
		t.Run(c.name, func(t *testing.T) {
			r, port := newFinishRig(t)
			port.mergeErr = c.err

			err := r.e.svc.FinishMerge(ctx, "r1", completedRun("pushed", "m1"))

			if !c.is(err) {
				t.Errorf("error %v, want %T", err, c.err)
			}
			if got := r.recordOf(t); got.Outcome != domain.MergeVerified || got.Commit != "m1" {
				t.Fatalf("record %+v, want verified at m1", got)
			}
			r.heads.asked = nil
			port.mergeErr = nil

			err = r.e.svc.FinishMerge(ctx, "r1", completedRun("pushed", "m1"))

			if err != nil {
				t.Fatalf("second follow-up: error %v, want none", err)
			}
			if len(r.heads.asked) != 0 {
				t.Errorf("heads read by the second follow-up: %v, want none", r.heads.asked)
			}
			events := r.events(t)
			if n := countOf(events, domain.VerificationPassed); n != 1 {
				t.Errorf("verification_passed events: %d, want 1", n)
			}
			if got := r.recordOf(t); got.Outcome != domain.MergeMerged || got.Commit != "m1" {
				t.Errorf("record %+v, want merged at m1", got)
			}
			if last := events[len(events)-1]; last.Type != domain.MainAdvanced {
				t.Errorf("last event %+v, want main_advanced", last)
			}
		})
	}

	t.Run("forge_refused 405 is recorded with the event and its status", func(t *testing.T) {
		r, port := newFinishRig(t)
		port.mergeErr = &application.MergeRefusedError{Code: "forge_refused", Status: 405}

		err := r.e.svc.FinishMerge(ctx, "r1", completedRun("pushed", "m1"))

		if err != nil {
			t.Fatalf("error %v, want none", err)
		}
		if got := r.recordOf(t); got.Outcome != domain.MergeForgeRefused || got.ForgeStatus != 405 {
			t.Errorf("record %+v, want forge_refused with 405", got)
		}
		if last := r.lastEvent(t); last.Type != domain.ForgeRefused || last.Status != 405 {
			t.Errorf("last event %+v, want forge_refused with the status 405", last)
		}
	})

	for _, c := range []struct {
		push, message, cause string
	}{
		{"default_branch", "", "default_branch"},
		{"rejected", "", "rejected"},
		{"detached", "", "detached"},
		{"failed", "remote: refused", "failed"},
	} {
		t.Run("push "+c.push+" records run_failed and appends verification_failed with the cause "+c.cause+", with no forge call", func(t *testing.T) {
			r, port := newFinishRig(t)
			end := application.MergeRunEnd{State: "completed", PushStatus: c.push, PushCommit: "m1", PushMessage: c.message}

			err := r.e.svc.FinishMerge(ctx, "r1", end)

			if err != nil {
				t.Fatalf("error %v, want none", err)
			}
			wantCalls(t, port)
			if len(r.heads.asked) != 0 {
				t.Errorf("heads read: %v, want none", r.heads.asked)
			}
			if got := r.recordOf(t); got.Outcome != domain.MergeRunFailed {
				t.Errorf("record %+v, want run_failed", got)
			}
			if last := r.lastEvent(t); last.Type != domain.VerificationFailed || last.Cause != c.cause {
				t.Errorf("last event %+v, want verification_failed with the cause %s", last, c.cause)
			}
		})
	}
}

func TestFinishMergeNotConfigured(t *testing.T) {
	ctx := context.Background()
	for _, c := range []struct {
		name  string
		unset func(*application.Service)
		port  string
	}{
		{"a nil GateEvents gives a NotConfiguredError from FinishMerge", func(s *application.Service) { s.GateEvents = nil }, "GateEvents"},
		{"a nil GateReader gives a NotConfiguredError from FinishMerge", func(s *application.Service) { s.GateReader = nil }, "GateReader"},
	} {
		t.Run(c.name, func(t *testing.T) {
			r, _ := newFinishRig(t)
			c.unset(r.e.svc)

			err := r.e.svc.FinishMerge(ctx, "r1", completedRun("pushed", "m1"))

			missing, ok := errors.AsType[*application.NotConfiguredError](err)
			if !ok || missing.Port != c.port {
				t.Errorf("error %v, want a NotConfiguredError for %s", err, c.port)
			}
			if got := r.recordOf(t); got.Outcome != "" {
				t.Errorf("record %+v, want no outcome", got)
			}
		})
	}
}
