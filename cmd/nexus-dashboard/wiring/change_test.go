package wiring

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	projapp "github.com/gplanchat/susan/internal/projects/application"
	projdomain "github.com/gplanchat/susan/internal/projects/domain"
	runsdomain "github.com/gplanchat/susan/internal/runs/domain"
)

const repo = "gplanchat/susan"

// changeForge serves heads, files and directory entries from maps and counts the forge calls (Commit, File, Entries).
type changeForge struct {
	mu      sync.Mutex                     // the reader calls the forge from several goroutines
	heads   map[string]string              // branch -> commit
	files   map[string]map[string]string   // commit -> path -> content
	entries map[string]map[string][]string // commit -> dir -> names
	err     error
	calls   int
	// entered and release, when set, hold the first Commit until release is closed; entered is then cleared.
	entered chan struct{}
	release chan struct{}
}

func newChangeForge() *changeForge {
	return &changeForge{heads: map[string]string{}, files: map[string]map[string]string{}, entries: map[string]map[string][]string{}}
}

// branch creates a branch whose head is a commit of its own name.
func (f *changeForge) branch(name string) string {
	sha := "sha-" + name
	f.heads[name] = sha
	if f.files[sha] == nil {
		f.files[sha] = map[string]string{}
	}
	if f.entries[sha] == nil {
		f.entries[sha] = map[string][]string{}
	}
	return sha
}

func (f *changeForge) Commit(_ context.Context, repository, branch string) (string, bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls++
	if entered := f.entered; entered != nil {
		f.entered = nil
		close(entered)
		<-f.release
	}
	if f.err != nil {
		return "", false, f.err
	}
	sha, ok := f.heads[branch]
	return sha, ok, nil
}

func (f *changeForge) File(_ context.Context, repository, ref, path string) ([]byte, bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls++
	if f.err != nil {
		return nil, false, f.err
	}
	content, ok := f.files[ref][path]
	return []byte(content), ok, nil
}

func (f *changeForge) Entries(_ context.Context, repository, ref, dir string) ([]string, bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls++
	if f.err != nil {
		return nil, false, f.err
	}
	names, ok := f.entries[ref][dir]
	return names, ok, nil
}

func (f *changeForge) CloneURL(repository string) string {
	return "https://forge.test/" + repository + ".git"
}

func (f *changeForge) BranchURL(repository, branch string) string {
	return "https://forge.test/" + repository + "/src/branch/" + branch
}

// tasksFile holds total numbered tasks, the first done of them checked, each with a slice, and the criteria of a Definition of
// Done, slices and criteria all checked so that counting them shows.
func tasksFile(done, total int) string {
	var b strings.Builder
	b.WriteString("# Tasks\n\n## 1. Work\n\n")
	for i := 1; i <= total; i++ {
		box := " "
		if i <= done {
			box = "x"
		}
		fmt.Fprintf(&b, "- [%s] 1.%d Task %d\n  - [x] 1.%d.1 [go] [unit] Slice of task %d\n", box, i, i, i, i)
	}
	b.WriteString("\n## Definition of Done\n\n- [x] D1 Every test passes\n- [x] D2 The docs are up to date\n")
	return b.String()
}

type fakeClock struct{ now time.Time }

func (c *fakeClock) Now() time.Time { return c.now }

// changeDirectory is the directory of projects in memory: project -> repository.
type changeDirectory map[string]string

func (d changeDirectory) Repository(project string) (string, bool) {
	repository, ok := d[project]
	return repository, ok
}

func newChangeReader(forge *changeForge, clock *fakeClock) *ChangeReader {
	return readerWith(forge, clock, changeDirectory{"other": "gplanchat/other", "susan": repo})
}

func readerWith(forge *changeForge, clock *fakeClock, directory changeDirectory) *ChangeReader {
	return &ChangeReader{Files: forge, Directory: directory, TTL: 30 * time.Second, Now: clock.Now}
}

func startClock() *fakeClock { return &fakeClock{now: time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)} }

const (
	draftingBranch = "docs/propose-export-csv"
	changeBranch   = "change/export-csv"
	tasksPath      = "openspec/changes/export-csv/tasks.md"
	acceptancePath = "openspec/changes/export-csv/acceptance.yaml"
	archiveDir     = "openspec/changes/archive"
)

func read(t *testing.T, r *ChangeReader, change string) projapp.ChangeProgress {
	t.Helper()
	progress, err := r.Progress(context.Background(), "susan", change)
	if err != nil {
		t.Fatalf("Progress(susan, %s) err = %v", change, err)
	}
	return progress
}

func TestChangeReaderDraft(t *testing.T) {
	forge := newChangeForge()
	forge.branch("main")
	forge.files[forge.branch(draftingBranch)][tasksPath] = tasksFile(0, 12)

	got := read(t, newChangeReader(forge, startClock()), "export-csv")

	want := projapp.ChangeProgress{
		Known: true, DraftingBranch: true, Accepted: projapp.PlaceNone, Archived: projapp.PlaceNone,
		Tasks: &projapp.TaskCount{Done: 0, Total: 12}, DraftingBranchURL: "https://forge.test/" + repo + "/src/branch/" + draftingBranch,
	}
	assertProgress(t, got, want)
}

func TestChangeReaderAcceptedOnBranch(t *testing.T) {
	forge := newChangeForge()
	forge.branch("main")
	drafting := forge.branch(draftingBranch)
	forge.files[drafting][tasksPath] = tasksFile(0, 12)
	forge.files[drafting][acceptancePath] = "accepted: true\n"

	got := read(t, newChangeReader(forge, startClock()), "export-csv")

	if got.Accepted != projapp.PlaceBranch {
		t.Errorf("Accepted = %q, want %q: acceptance.yaml is on the drafting branch only", got.Accepted, projapp.PlaceBranch)
	}
	if got.DraftingBranchURL != "https://forge.test/"+repo+"/src/branch/"+draftingBranch {
		t.Errorf("DraftingBranchURL = %q, want the link to the drafting branch", got.DraftingBranchURL)
	}
}

func TestChangeReaderAcceptedOnMain(t *testing.T) {
	forge := newChangeForge()
	main := forge.branch("main")
	forge.files[main][tasksPath] = tasksFile(0, 12)
	forge.files[main][acceptancePath] = "accepted: true\n"

	got := read(t, newChangeReader(forge, startClock()), "export-csv")

	if got.Accepted != projapp.PlaceMain || got.DraftingBranch || got.DraftingBranchURL != "" {
		t.Errorf("progress = %+v, want acceptance main and no drafting branch", got)
	}
}

func TestChangeReaderApplying(t *testing.T) {
	forge := newChangeForge()
	main := forge.branch("main")
	forge.files[main][tasksPath] = tasksFile(0, 12)
	forge.files[main][acceptancePath] = "accepted: true\n"
	forge.files[forge.branch(changeBranch)][tasksPath] = tasksFile(5, 12)

	got := read(t, newChangeReader(forge, startClock()), "export-csv")

	if got.Tasks == nil || *got.Tasks != (projapp.TaskCount{Done: 5, Total: 12}) {
		t.Errorf("Tasks = %+v, want 5 of 12 read from %s, not the 0 of 12 of main", got.Tasks, changeBranch)
	}
	if got.ChangeBranchURL != "https://forge.test/"+repo+"/src/branch/"+changeBranch {
		t.Errorf("ChangeBranchURL = %q, want the link to the change branch", got.ChangeBranchURL)
	}
	if got.ChangeBranch != changeBranch {
		t.Errorf("ChangeBranch = %q, want %q", got.ChangeBranch, changeBranch)
	}
}

// Pack openspec-tdd 0.11.0 pushes <type>/<name>, or feat/<change> for an untyped name, and keeps change/<change> of an
// older pack while the first one does not exist.
func TestChangeReaderBuildBranchOfPack011(t *testing.T) {
	tests := []struct {
		name     string
		change   string
		branches map[string]int // branch -> done tasks of 12
		want     string
		done     int
	}{
		{"typed change on its typed branch", "feat-export", map[string]int{"feat/export": 5}, "feat/export", 5},
		{"untyped change applied by pack 0.11", "export-csv", map[string]int{"feat/export-csv": 4}, "feat/export-csv", 4},
		{"typed change applied by pack 0.10", "feat-export", map[string]int{"change/feat-export": 2}, "change/feat-export", 2},
		{"both branches: the one the pack pushes", "feat-export", map[string]int{"feat/export": 7, "change/feat-export": 2}, "feat/export", 7},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			forge := newChangeForge()
			forge.files[forge.branch("main")]["openspec/changes/"+tt.change+"/tasks.md"] = tasksFile(0, 12)
			for branch, done := range tt.branches {
				forge.files[forge.branch(branch)]["openspec/changes/"+tt.change+"/tasks.md"] = tasksFile(done, 12)
			}

			got := read(t, newChangeReader(forge, startClock()), tt.change)

			if got.ChangeBranch != tt.want || got.ChangeBranchURL != "https://forge.test/"+repo+"/src/branch/"+tt.want {
				t.Errorf("ChangeBranch = %q, ChangeBranchURL = %q, want %q and its link", got.ChangeBranch, got.ChangeBranchURL, tt.want)
			}
			if got.Tasks == nil || *got.Tasks != (projapp.TaskCount{Done: tt.done, Total: 12}) {
				t.Errorf("Tasks = %+v, want %d of 12 read on %s", got.Tasks, tt.done, tt.want)
			}
		})
	}
	t.Run("no build branch", func(t *testing.T) {
		forge := newChangeForge()
		forge.branch("main")

		got := read(t, newChangeReader(forge, startClock()), "feat-export")

		if got.ChangeBranch != "" || got.ChangeBranchURL != "" {
			t.Errorf("ChangeBranch = %q, ChangeBranchURL = %q, want both empty", got.ChangeBranch, got.ChangeBranchURL)
		}
	})
}

func TestChangeReaderArchivedOnMain(t *testing.T) {
	tests := []struct {
		name    string
		entries []string
		want    projapp.Place
	}{
		{"dated folder of the change gives main", []string{"2026-11-02-import-xml", "2026-12-01-export-csv"}, projapp.PlaceMain},
		{"folder of another change with the same prefix does not match", []string{"2026-12-01-export-csv-v2"}, projapp.PlaceNone},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			forge := newChangeForge()
			forge.entries[forge.branch("main")][archiveDir] = tt.entries

			got := read(t, newChangeReader(forge, startClock()), "export-csv")

			if got.Archived != tt.want {
				t.Errorf("Archived = %q, want %q", got.Archived, tt.want)
			}
		})
	}
}

func TestChangeReaderNoNumberedTask(t *testing.T) {
	forge := newChangeForge()
	forge.branch("main")
	forge.files[forge.branch(draftingBranch)][tasksPath] = "# Tasks\n\nTo be written.\n\n- [x] D1 Every test passes\n"

	got := read(t, newChangeReader(forge, startClock()), "export-csv")

	if got.Tasks == nil || *got.Tasks != (projapp.TaskCount{}) {
		t.Errorf("Tasks = %+v, want 0 of 0", got.Tasks)
	}
}

func TestChangeReaderReviewCounts(t *testing.T) {
	forge := newChangeForge()
	forge.branch("main")
	drafting := forge.branch(draftingBranch)
	forge.files[drafting][tasksPath] = tasksFile(0, 12)
	forge.files[drafting][reviewPath] = reviewFile("Blocker", "Blocker", "Major", "Nit", "Minor", "Nit")

	got := read(t, newChangeReader(forge, startClock()), "export-csv")

	want := projapp.ChangeProgress{
		Known: true, DraftingBranch: true, Accepted: projapp.PlaceNone, Archived: projapp.PlaceNone,
		Tasks: &projapp.TaskCount{Done: 0, Total: 12}, DraftingBranchURL: "https://forge.test/" + repo + "/src/branch/" + draftingBranch,
		Review: &projdomain.ReviewCounts{Blocking: 2, NonBlocking: 1, Nitpick: 3},
	}
	assertProgress(t, got, want)
}

func TestChangeReaderReviewAbsent(t *testing.T) {
	forge := newChangeForge()
	forge.files[forge.branch("main")][tasksPath] = tasksFile(0, 12)
	forge.branch(draftingBranch)

	got := read(t, newChangeReader(forge, startClock()), "export-csv")

	if got.Review != nil {
		t.Errorf("Review = %+v, want nil: no branch holds the review record", got.Review)
	}
}

func TestChangeReaderReviewCorrupt(t *testing.T) {
	forge := newChangeForge()
	forge.branch("main")
	drafting := forge.branch(draftingBranch)
	forge.files[drafting][tasksPath] = tasksFile(3, 12)
	forge.files[drafting][reviewPath] = "{"

	got := read(t, newChangeReader(forge, startClock()), "export-csv")

	want := projapp.ChangeProgress{
		Known: true, DraftingBranch: true, Accepted: projapp.PlaceNone, Archived: projapp.PlaceNone,
		Tasks: &projapp.TaskCount{Done: 3, Total: 12}, DraftingBranchURL: "https://forge.test/" + repo + "/src/branch/" + draftingBranch,
	}
	assertProgress(t, got, want)
}

func TestChangeReaderReviewStatus(t *testing.T) {
	tests := []struct {
		name       string
		record     string // empty: no review record on any branch
		wantStatus string
		wantReview bool
	}{
		{"record of status waiting gives the status waiting", `{"status": "waiting", "findings": []}`, "waiting", true},
		{"no record gives an empty status", "", "", false},
		{"corrupt record gives an empty status and no counts", `{"status": "waiting", "findings": [`, "", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			forge := newChangeForge()
			forge.branch("main")
			drafting := forge.branch(draftingBranch)
			forge.files[drafting][tasksPath] = tasksFile(0, 12)
			if tt.record != "" {
				forge.files[drafting][reviewPath] = tt.record
			}

			got := read(t, newChangeReader(forge, startClock()), "export-csv")

			if got.ReviewStatus != tt.wantStatus {
				t.Errorf("ReviewStatus = %q, want %q", got.ReviewStatus, tt.wantStatus)
			}
			if (got.Review != nil) != tt.wantReview {
				t.Errorf("Review = %+v, want counts present: %v", got.Review, tt.wantReview)
			}
		})
	}
}

func TestChangeReaderCallCount(t *testing.T) {
	t.Run("only main exists: 8 calls", func(t *testing.T) {
		forge := newChangeForge()
		forge.branch("main")

		read(t, newChangeReader(forge, startClock()), "export-csv")

		if forge.calls != 8 {
			t.Errorf("forge calls = %d, want 8 (4 heads, acceptance, archive, tasks and review on main)", forge.calls)
		}
	})
	t.Run("every branch and file present: 13 calls at most", func(t *testing.T) {
		forge := newChangeForge()
		for _, branch := range []string{"main", draftingBranch, "feat/export-csv", changeBranch} {
			sha := forge.branch(branch)
			forge.files[sha][tasksPath] = tasksFile(3, 12)
			forge.files[sha][acceptancePath] = "accepted: true\n"
			forge.entries[sha][archiveDir] = []string{"2026-12-01-export-csv"}
			forge.files[sha][reviewPath] = reviewFile("Blocker")
		}

		read(t, newChangeReader(forge, startClock()), "export-csv")

		// The upper bound is the ceiling of the ponytail: comment of ChangeReader.Progress.
		if forge.calls < 3 || forge.calls > 13 {
			t.Errorf("forge calls = %d, want between 3 and 13", forge.calls)
		}
	})
}

func TestChangeReaderUntrackedProject(t *testing.T) {
	tests := []struct {
		name      string
		directory changeDirectory
	}{
		{"project the directory does not list", changeDirectory{"other": "gplanchat/other"}},
		{"project listed with an empty repository", changeDirectory{"susan": ""}},
		{"project listed on an external forge", changeDirectory{"susan": "github.com:gplanchat/susan"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			forge := newChangeForge()
			forge.branch("main")
			r := readerWith(forge, startClock(), tt.directory)

			got, err := r.Progress(context.Background(), "susan", "export-csv")

			if err != nil {
				t.Fatalf("err = %v, want nil", err)
			}
			if got.Known || got.Reason != projapp.UntrackedProject {
				t.Errorf("progress = %+v, want unknown with reason %q", got, projapp.UntrackedProject)
			}
			if forge.calls != 0 {
				t.Errorf("forge calls = %d, want none for a project without repository on the forge", forge.calls)
			}
		})
	}
	t.Run("project unlisted at a first read and listed at a second is read on the forge at the second", func(t *testing.T) {
		forge := newChangeForge()
		forge.branch("main")
		directory := changeDirectory{}
		clock := startClock()
		r := readerWith(forge, clock, directory)

		first, err := r.Progress(context.Background(), "susan", "export-csv")
		if err != nil || first.Known || first.Reason != projapp.UntrackedProject {
			t.Fatalf("first read = %+v, %v, want untracked-project", first, err)
		}
		directory["susan"] = repo
		clock.now = clock.now.Add(time.Second)
		second := read(t, r, "export-csv")

		if !second.Known {
			t.Errorf("second read = %+v, want a known progress: the untracked answer is not kept", second)
		}
		if forge.calls == 0 {
			t.Errorf("the second read made no forge call")
		}
	})
}

func TestChangeReaderCache(t *testing.T) {
	t.Run("two reads within 30 s make one series of calls, a read at 30 s makes a second", func(t *testing.T) {
		forge := newChangeForge()
		forge.files[forge.branch(draftingBranch)][tasksPath] = tasksFile(0, 12)
		forge.branch("main")
		clock := startClock()
		r := newChangeReader(forge, clock)

		read(t, r, "export-csv")
		first := forge.calls
		if first == 0 {
			t.Fatalf("the first read made no forge call")
		}
		clock.now = clock.now.Add(29 * time.Second)
		if got := read(t, r, "export-csv"); !got.Known || got.Tasks == nil || got.Tasks.Total != 12 {
			t.Errorf("kept progress = %+v, want the one read first", got)
		}
		if forge.calls != first {
			t.Errorf("forge calls = %d after a read at 29 s, want %d", forge.calls, first)
		}
		clock.now = clock.now.Add(time.Second)
		read(t, r, "export-csv")
		if forge.calls != 2*first {
			t.Errorf("forge calls = %d after a read at 30 s, want %d", forge.calls, 2*first)
		}
	})
	t.Run("failed read is returned wrapped and not kept", func(t *testing.T) {
		forge := newChangeForge()
		forge.branch("main")
		boom := errors.New("forge down")
		forge.err = boom
		clock := startClock()
		r := newChangeReader(forge, clock)

		_, err := r.Progress(context.Background(), "susan", "export-csv")

		var problem *ChangeProgressError
		if !errors.As(err, &problem) {
			t.Fatalf("err = %v, want a *ChangeProgressError", err)
		}
		if problem.Unwrap() != boom || problem.Repository != repo || problem.Change != "export-csv" {
			t.Errorf("error = %+v, want repository %s, change export-csv and the forge error as cause", problem, repo)
		}
		forge.err = nil
		before := forge.calls
		clock.now = clock.now.Add(5 * time.Second)
		read(t, r, "export-csv")
		if forge.calls == before {
			t.Errorf("the read after a failure made no forge call")
		}
	})
	t.Run("archive on main read at 0 s is returned at 10 minutes without call", func(t *testing.T) {
		forge := newChangeForge()
		forge.entries[forge.branch("main")][archiveDir] = []string{"2026-12-01-export-csv"}
		clock := startClock()
		r := newChangeReader(forge, clock)

		read(t, r, "export-csv")
		before := forge.calls
		clock.now = clock.now.Add(10 * time.Minute)
		got := read(t, r, "export-csv")

		if got.Archived != projapp.PlaceMain {
			t.Errorf("Archived = %q, want main", got.Archived)
		}
		if forge.calls != before {
			t.Errorf("forge calls = %d at 10 minutes, want %d: an archived change is kept without expiry", forge.calls, before)
		}
	})
}

func TestChangeReaderRetain(t *testing.T) {
	t.Run("Retain of export-csv only drops import-xml and keeps export-csv", func(t *testing.T) {
		forge := newChangeForge()
		forge.branch("main")
		clock := startClock()
		r := newChangeReader(forge, clock)
		read(t, r, "export-csv")
		read(t, r, "import-xml")

		r.Retain([]projapp.ChangeRef{{Project: "susan", Change: "export-csv"}})
		clock.now = clock.now.Add(time.Second)

		before := forge.calls
		read(t, r, "export-csv")
		if forge.calls != before {
			t.Errorf("export-csv made %d forge calls, want none: Retain keeps it", forge.calls-before)
		}
		read(t, r, "import-xml")
		if forge.calls == before {
			t.Errorf("import-xml made no forge call: Retain drops it")
		}
	})
	t.Run("a ChangeRef of a project the directory does not list keeps nothing", func(t *testing.T) {
		forge := newChangeForge()
		forge.branch("main")
		clock := startClock()
		r := newChangeReader(forge, clock)
		read(t, r, "export-csv")

		r.Retain([]projapp.ChangeRef{{Project: "unknown", Change: "export-csv"}})
		clock.now = clock.now.Add(time.Second)

		before := forge.calls
		read(t, r, "export-csv")
		if forge.calls == before {
			t.Errorf("export-csv of susan made no forge call: a ChangeRef of an unlisted project keeps nothing")
		}
	})
}

func assertProgress(t *testing.T, got, want projapp.ChangeProgress) {
	t.Helper()
	if (got.Tasks == nil) != (want.Tasks == nil) || (got.Tasks != nil && *got.Tasks != *want.Tasks) {
		t.Errorf("Tasks = %+v, want %+v", got.Tasks, want.Tasks)
	}
	got.Tasks, want.Tasks = nil, nil
	if (got.Review == nil) != (want.Review == nil) || (got.Review != nil && *got.Review != *want.Review) {
		t.Errorf("Review = %+v, want %+v", got.Review, want.Review)
	}
	got.Review, want.Review = nil, nil
	if got != want {
		t.Errorf("progress = %+v, want %+v", got, want)
	}
}

// runItems links runs to items; err, when set, fails every lookup.
type runItems struct {
	links map[projdomain.RunID]projdomain.ItemID
	err   error
}

func (r runItems) ItemOf(_ context.Context, run projdomain.RunID) (projdomain.ItemID, bool, error) {
	if r.err != nil {
		return "", false, r.err
	}
	item, ok := r.links[run]
	return item, ok, nil
}

// itemRepository serves items from a map; err, when set, fails every Find.
type itemRepository struct {
	projapp.ItemRepository
	items map[projdomain.ItemID]*projdomain.Item
	err   error
}

func (r itemRepository) Find(_ context.Context, id projdomain.ItemID) (*projdomain.Item, bool, error) {
	if r.err != nil {
		return nil, false, r.err
	}
	item, ok := r.items[id]
	return item, ok, nil
}

// recordingPublisher keeps every batch it receives.
type recordingPublisher struct{ batches [][]runsdomain.Event }

func (p *recordingPublisher) Publish(_ context.Context, events []runsdomain.Event) error {
	p.batches = append(p.batches, events)
	return nil
}

func exportItem(t *testing.T) *projdomain.Item {
	t.Helper()
	item, err := projdomain.NewItem(projdomain.ItemSpec{
		ID: "item-1", Type: projdomain.Task, Title: "Export CSV", Priority: projdomain.P2, Change: "export-csv", Project: "susan",
		Creator: projdomain.Creator{Kind: projdomain.Human, Name: "gregory"},
	})
	if err != nil {
		t.Fatal(err)
	}
	return item
}

func TestProgressEvictionDropsTheChangeOfTheRun(t *testing.T) {
	ctx := context.Background()
	finished := func(clock *fakeClock) []runsdomain.Event {
		return []runsdomain.Event{
			runsdomain.StepChanged{RunID: "run-1", At: clock.now},
			runsdomain.RunFinished{RunID: "run-1", Status: runsdomain.RunCompleted, At: clock.now},
		}
	}
	setup := func(t *testing.T, links runItems, items itemRepository) (*changeForge, *fakeClock, *ChangeReader, *recordingPublisher, ProgressEviction) {
		forge := newChangeForge()
		forge.branch("main")
		clock := startClock()
		reader := newChangeReader(forge, clock)
		next := &recordingPublisher{}
		return forge, clock, reader, next, ProgressEviction{
			Next: next, Runs: links, Items: items, Progress: reader, Log: slog.New(slog.DiscardHandler),
		}
	}
	linked := func(t *testing.T) (runItems, itemRepository) {
		item := exportItem(t)
		return runItems{links: map[projdomain.RunID]projdomain.ItemID{"run-1": item.ID()}},
			itemRepository{items: map[projdomain.ItemID]*projdomain.Item{item.ID(): item}}
	}
	assertPassedOn := func(t *testing.T, next *recordingPublisher, batch []runsdomain.Event) {
		t.Helper()
		if len(next.batches) != 1 || !reflect.DeepEqual(next.batches[0], batch) {
			t.Errorf("next publisher received %+v, want the one batch %+v", next.batches, batch)
		}
	}

	t.Run("run finished 10 s after a read: the read at 11 s reaches the forge and the batch is passed on", func(t *testing.T) {
		links, items := linked(t)
		forge, clock, reader, next, eviction := setup(t, links, items)
		read(t, reader, "export-csv")
		before := forge.calls

		clock.now = clock.now.Add(10 * time.Second)
		batch := finished(clock)
		if err := eviction.Publish(ctx, batch); err != nil {
			t.Fatalf("Publish err = %v", err)
		}
		clock.now = clock.now.Add(time.Second)
		read(t, reader, "export-csv")

		if forge.calls == before {
			t.Errorf("the read at 11 s made no forge call: the progress of export-csv was not dropped")
		}
		assertPassedOn(t, next, batch)
	})

	t.Run("run without item still passes the batch on", func(t *testing.T) {
		_, items := linked(t)
		_, clock, _, next, eviction := setup(t, runItems{}, items)
		batch := finished(clock)

		if err := eviction.Publish(ctx, batch); err != nil {
			t.Fatalf("Publish err = %v", err)
		}
		assertPassedOn(t, next, batch)
	})

	t.Run("failed run lookup still passes the batch on", func(t *testing.T) {
		_, items := linked(t)
		_, clock, _, next, eviction := setup(t, runItems{err: errors.New("links down")}, items)
		batch := finished(clock)

		if err := eviction.Publish(ctx, batch); err != nil {
			t.Fatalf("Publish err = %v", err)
		}
		assertPassedOn(t, next, batch)
	})

	t.Run("failed item lookup still passes the batch on", func(t *testing.T) {
		links, _ := linked(t)
		_, clock, _, next, eviction := setup(t, links, itemRepository{err: errors.New("items down")})
		batch := finished(clock)

		if err := eviction.Publish(ctx, batch); err != nil {
			t.Fatalf("Publish err = %v", err)
		}
		assertPassedOn(t, next, batch)
	})

	t.Run("read blocked in the forge while Forget runs stores nothing", func(t *testing.T) {
		links, items := linked(t)
		forge, clock, reader, _, eviction := setup(t, links, items)
		entered, release := make(chan struct{}), make(chan struct{})
		forge.entered, forge.release = entered, release
		done := make(chan error)
		go func() {
			_, err := reader.Progress(ctx, "susan", "export-csv")
			done <- err
		}()
		select {
		case <-entered:
		case <-time.After(5 * time.Second):
			t.Fatalf("the read never reached the forge")
		}

		if err := eviction.Publish(ctx, finished(clock)); err != nil {
			t.Fatalf("Publish err = %v", err)
		}
		close(release)
		if err := <-done; err != nil {
			t.Fatalf("blocked read err = %v", err)
		}
		before := forge.calls
		read(t, reader, "export-csv")

		if forge.calls == before {
			t.Errorf("the read after the release made no forge call: the blocked read stored a value fetched before Forget")
		}
	})
}

// Scenario « Repository not yet a project »: an item whose project is the owner/repo of a repository of the forge that no cluster
// project holds yet reads its change in that repository.
func TestChangeReaderRepositoryWithoutClusterProject(t *testing.T) {
	forge := newChangeForge()
	forge.branch("main")
	forge.files[forge.branch(draftingBranch)][tasksPath] = tasksFile(0, 3)
	r := readerWith(forge, startClock(), changeDirectory{"susan": repo})

	got, err := r.Progress(context.Background(), "acme/api", "export-csv")
	if err != nil {
		t.Fatal(err)
	}
	if !got.Known || got.DraftingBranchURL != "https://forge.test/acme/api/src/branch/"+draftingBranch {
		t.Errorf("progress = %+v, want a known progress read in acme/api", got)
	}

	for _, project := range []string{"unknown", "github.com:acme/api", "a/b/c"} {
		if got, _ := r.Progress(context.Background(), project, "export-csv"); got.Known || got.Reason != projapp.UntrackedProject {
			t.Errorf("Progress(%q) = %+v, want untracked-project", project, got)
		}
	}
}

// slowForge holds each call of the forge for a while and records how many calls of each kind ran at once.
type slowForge struct {
	*changeForge
	mu                 sync.Mutex
	inHeads, inFiles   int // calls in flight
	maxHeads, maxFiles int
}

func (s *slowForge) hold(inFlight, max *int) func() {
	s.mu.Lock()
	*inFlight++
	if *inFlight > *max {
		*max = *inFlight
	}
	s.mu.Unlock()
	time.Sleep(50 * time.Millisecond)
	return func() { s.mu.Lock(); *inFlight--; s.mu.Unlock() }
}

func (s *slowForge) Commit(ctx context.Context, repository, branch string) (string, bool, error) {
	defer s.hold(&s.inHeads, &s.maxHeads)()
	return s.changeForge.Commit(ctx, repository, branch)
}

func (s *slowForge) File(ctx context.Context, repository, ref, path string) ([]byte, bool, error) {
	defer s.hold(&s.inFiles, &s.maxFiles)()
	return s.changeForge.File(ctx, repository, ref, path)
}

func (s *slowForge) Entries(ctx context.Context, repository, ref, dir string) ([]string, bool, error) {
	defer s.hold(&s.inFiles, &s.maxFiles)()
	return s.changeForge.Entries(ctx, repository, ref, dir)
}

// TestChangeReaderReadsTheForgeConcurrently: a forge that answers in 1 to 2 s per call made the 3 to 11 calls of one change
// miss the deadline of the progress (5 s) when they ran one after the other.
func TestChangeReaderReadsTheForgeConcurrently(t *testing.T) {
	forge := &slowForge{changeForge: newChangeForge()}
	for _, branch := range []string{"main", draftingBranch} {
		sha := forge.branch(branch)
		forge.files[sha][tasksPath] = tasksFile(3, 12)
	}
	r := &ChangeReader{Files: forge, Directory: changeDirectory{"susan": repo}, TTL: 30 * time.Second, Now: startClock().Now}

	progress := read(t, r, "export-csv")

	if forge.maxHeads < 4 {
		t.Errorf("heads read at once: %d, want the 4 branches together", forge.maxHeads)
	}
	if forge.maxFiles < 3 {
		t.Errorf("files read at once: %d, want acceptance, archive and tasks together", forge.maxFiles)
	}
	if !progress.Known || progress.Tasks == nil || progress.Tasks.Done != 3 || progress.Accepted != projapp.PlaceNone {
		t.Errorf("progress = %+v", progress)
	}
}

// unloadedDirectory is the directory of the projects before its first read from the operator: it lists no project yet.
type unloadedDirectory struct{}

func (unloadedDirectory) Repository(string) (string, bool) { return "", false }
func (unloadedDirectory) Loaded() bool                     { return false }

// Right after a restart, before the list of the projects is read from the operator, a project is not untracked: its
// progress is unknown for the moment, and the card says to reload instead of telling to declare the project.
func TestChangeReaderBeforeTheDirectoryIsRead(t *testing.T) {
	forge := newChangeForge()
	forge.branch("main")
	r := &ChangeReader{Files: forge, Directory: unloadedDirectory{}, TTL: 30 * time.Second, Now: startClock().Now}

	got, err := r.Progress(context.Background(), "susan-dev", "export-csv")

	if err != nil {
		t.Fatalf("err = %v, want nil", err)
	}
	if got.Known || got.Reason != projapp.ForgeUnavailable {
		t.Errorf("progress = %+v, want unknown with reason %q", got, projapp.ForgeUnavailable)
	}
}

// Spec dashboard-api, scenario "Draft of a gated project", and design D7: on a gated project the progress ignores
// acceptance.yaml; acceptance reads main once proposal.md is on the default branch, never branch.
func TestChangeProgressGated(t *testing.T) {
	const proposalPath = "openspec/changes/export-csv/proposal.md"
	cases := []struct {
		name  string
		gated bool
		setup func(forge *changeForge)
		want  projapp.Place
	}{
		{"gated project: proposal.md on main and no acceptance.yaml reads acceptance main", true, func(f *changeForge) {
			f.files[f.branch("main")][proposalPath] = "# Proposal\n"
		}, projapp.PlaceMain},
		{"gated project: acceptance.yaml on the drafting branch only reads acceptance none", true, func(f *changeForge) {
			f.branch("main")
			drafting := f.branch(draftingBranch)
			f.files[drafting][proposalPath] = "# Proposal\n"
			f.files[drafting][acceptancePath] = "accepted: true\n"
		}, projapp.PlaceNone},
		{"project not gated: proposal.md on main and no acceptance.yaml reads acceptance none", false, func(f *changeForge) {
			f.files[f.branch("main")][proposalPath] = "# Proposal\n"
		}, projapp.PlaceNone},
		{"project not gated: acceptance.yaml on the drafting branch reads acceptance branch", false, func(f *changeForge) {
			f.branch("main")
			drafting := f.branch(draftingBranch)
			f.files[drafting][proposalPath] = "# Proposal\n"
			f.files[drafting][acceptancePath] = "accepted: true\n"
		}, projapp.PlaceBranch},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			forge := newChangeForge()
			c.setup(forge)
			reader := newChangeReader(forge, startClock())
			reader.Gated = func(project string) bool { return c.gated && project == "susan" }

			got := read(t, reader, "export-csv")

			if got.Accepted != c.want {
				t.Errorf("Accepted = %q, want %q", got.Accepted, c.want)
			}
		})
	}
}
