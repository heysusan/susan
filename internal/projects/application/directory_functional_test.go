package application_test

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/gplanchat/susan/internal/projects/application"
)

// memorySource is a ProjectSource in memory whose answer and error a test sets.
type memorySource struct {
	mu       sync.Mutex
	projects []application.ProjectRepository
	err      error
}

func (s *memorySource) Projects(context.Context) ([]application.ProjectRepository, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.err != nil {
		return nil, s.err
	}
	return slices.Clone(s.projects), nil
}

func (s *memorySource) answer(projects []application.ProjectRepository, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.projects, s.err = projects, err
}

var parkList = []application.ProjectRepository{
	{Project: "park", Repository: "gplanchat/park-app"},
	{Project: "local"},
}

func newDirectory(source *memorySource, logs *bytes.Buffer) *application.ProjectDirectory {
	log := slog.New(slog.DiscardHandler)
	if logs != nil {
		log = slog.New(slog.NewTextHandler(logs, nil))
	}
	return &application.ProjectDirectory{Source: source, Log: log}
}

func assertRepository(t *testing.T, d *application.ProjectDirectory, project, want string, wantOK bool) {
	t.Helper()
	got, ok := d.Repository(project)
	if got != want || ok != wantOK {
		t.Errorf("Repository(%q) = %q, %v; want %q, %v", project, got, ok, want, wantOK)
	}
}

// Scenarios « Repository of another name than the project » and « Project without repository ».
func TestDirectoryGivesTheRepositoryOfAProject(t *testing.T) {
	source := &memorySource{projects: parkList}
	d := newDirectory(source, nil)
	if err := d.Refresh(context.Background()); err != nil {
		t.Fatalf("Refresh: %v", err)
	}

	assertRepository(t, d, "park", "gplanchat/park-app", true)
	assertRepository(t, d, "local", "", false)
	assertRepository(t, d, "ghost", "", false)
}

// Scenario « Operator unreachable at start »: a failed read keeps the last list and is logged.
func TestDirectoryKeepsTheLastListOnFailure(t *testing.T) {
	var logs bytes.Buffer
	source := &memorySource{projects: parkList}
	d := newDirectory(source, &logs)
	if err := d.Refresh(context.Background()); err != nil {
		t.Fatalf("first Refresh: %v", err)
	}

	failure := &fakeFailure{port: "operator"}
	source.answer(nil, failure)
	if err := d.Refresh(context.Background()); !errors.Is(err, failure) {
		t.Errorf("second Refresh = %v; want the failure of the source", err)
	}

	assertRepository(t, d, "park", "gplanchat/park-app", true)
	if got := d.ForgeRepositories(); !slices.Equal(got, []string{"gplanchat/park-app"}) {
		t.Errorf("ForgeRepositories() = %v; want [gplanchat/park-app]", got)
	}
	if !strings.Contains(logs.String(), "projects not read from the operator") {
		t.Errorf("log = %q; want it to hold %q", logs.String(), "projects not read from the operator")
	}
}

// Scenario « New project » for the pull requests: only the repositories of the cluster forge, once each.
func TestDirectoryForgeRepositoriesSkipExternalOnes(t *testing.T) {
	source := &memorySource{projects: []application.ProjectRepository{
		{Project: "park", Repository: "gplanchat/park-app"},
		{Project: "app", Repository: "github.com:org/app"},
		{Project: "park-bis", Repository: "gplanchat/park-app"},
	}}
	d := newDirectory(source, nil)
	if err := d.Refresh(context.Background()); err != nil {
		t.Fatalf("Refresh: %v", err)
	}

	if got := d.ForgeRepositories(); !slices.Equal(got, []string{"gplanchat/park-app"}) {
		t.Errorf("ForgeRepositories() = %v; want [gplanchat/park-app]", got)
	}
}

// Scenario « Project resource deleted ».
func TestDirectoryLogsADroppedRepositoryOnce(t *testing.T) {
	var logs bytes.Buffer
	source := &memorySource{projects: parkList[:1]}
	d := newDirectory(source, &logs)
	for i, list := range [][]application.ProjectRepository{parkList[:1], {}, {}} {
		source.answer(list, nil)
		if err := d.Refresh(context.Background()); err != nil {
			t.Fatalf("Refresh %d: %v", i+1, err)
		}
	}

	var entries []string
	for line := range strings.Lines(logs.String()) {
		if strings.Contains(line, "a repository is no longer followed") {
			entries = append(entries, line)
		}
	}
	if len(entries) != 1 || !strings.Contains(entries[0], "repository=gplanchat/park-app") {
		t.Errorf("entries of a dropped repository = %q; want one naming gplanchat/park-app", entries)
	}
	if got := d.ForgeRepositories(); len(got) != 0 {
		t.Errorf("ForgeRepositories() = %v; want none", got)
	}
}

// Reads during a refresh: run by D2 with -race.
func TestDirectoryConcurrentReadsDuringRefresh(t *testing.T) {
	lists := [][]application.ProjectRepository{
		parkList,
		{{Project: "park", Repository: "gplanchat/park-app"}, {Project: "shop", Repository: "gplanchat/shop"}},
	}
	source := &memorySource{projects: lists[0]}
	d := newDirectory(source, nil)
	if err := d.Refresh(context.Background()); err != nil {
		t.Fatalf("first Refresh: %v", err)
	}

	var wrong atomic.Int64
	var wg sync.WaitGroup
	for range 50 {
		wg.Go(func() {
			if repo, ok := d.Repository("park"); repo != "gplanchat/park-app" || !ok {
				wrong.Add(1)
			}
			if !slices.Contains(d.ForgeRepositories(), "gplanchat/park-app") {
				wrong.Add(1)
			}
		})
	}
	for i := range 50 {
		source.answer(lists[i%2], nil)
		if err := d.Refresh(context.Background()); err != nil {
			t.Errorf("Refresh %d: %v", i+1, err)
		}
	}
	wg.Wait()

	if n := wrong.Load(); n != 0 {
		t.Errorf("%d reads missed gplanchat/park-app, which every list holds", n)
	}
}

// Right after a restart the directory has read nothing: it says so, so that a run is not started as if the project had no
// repository. A failed first read leaves it unloaded.
func TestTheDirectorySaysWhetherItHasReadTheProjects(t *testing.T) {
	source := &memorySource{err: errors.New("operator down")}
	d := newDirectory(source, nil)
	if d.Loaded() {
		t.Fatal("a directory that read nothing says it is loaded")
	}
	_ = d.Refresh(context.Background())
	if d.Loaded() {
		t.Fatal("a directory whose first read failed says it is loaded")
	}
	source.mu.Lock()
	source.err, source.projects = nil, parkList
	source.mu.Unlock()
	if err := d.Refresh(context.Background()); err != nil || !d.Loaded() {
		t.Fatalf("Refresh = %v, Loaded = %v; want a loaded directory", err, d.Loaded())
	}
}
