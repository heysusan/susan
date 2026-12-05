package application_test

import (
	"bytes"
	"context"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gplanchat/susan/internal/projects/application"
)

// readingForge is a Forge in memory with no pull request, which records the repositories it is asked to read.
type readingForge struct {
	mu    sync.Mutex
	reads []string
}

func (f *readingForge) OpenPullRequests(_ context.Context, repository string) ([]application.PullRequest, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.reads = append(f.reads, repository)
	return nil, nil
}

func (f *readingForge) PullRequest(_ context.Context, repository string, number int) (application.PullRequest, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.reads = append(f.reads, repository)
	return application.PullRequest{Repository: repository, Number: number}, nil
}

func (f *readingForge) Decode(application.Webhook) (application.WebhookNotice, bool, error) {
	return application.WebhookNotice{}, false, nil
}

// read gives the repositories read since the last call, sorted, without duplicate.
func (f *readingForge) read() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	got := slices.Clone(f.reads)
	f.reads = nil
	slices.Sort(got)
	return slices.Compact(got)
}

func newDirectorySync(source *memorySource, logs *bytes.Buffer) (*application.ForgeSync, *readingForge) {
	forge := &readingForge{}
	log := slog.New(slog.NewTextHandler(logs, nil))
	return &application.ForgeSync{
		Forge:     forge,
		Directory: &application.ProjectDirectory{Source: source, Log: log},
		Now:       func() time.Time { return now },
		Log:       log,
	}, forge
}

func assertRead(t *testing.T, forge *readingForge, want []string) {
	t.Helper()
	if got := forge.read(); !slices.Equal(got, want) {
		t.Errorf("repositories read = %v; want %v", got, want)
	}
}

// Scenario « Repository of another name than the project »: the pull requests of gplanchat/park-app are followed.
func TestForgeSyncDirectoryFollowsARepositoryOfAnotherName(t *testing.T) {
	var logs bytes.Buffer
	fs, forge := newDirectorySync(&memorySource{projects: parkList}, &logs)

	_ = fs.RefreshAll(context.Background())

	assertRead(t, forge, []string{"gplanchat/park-app"})
}

// Scenario « New project »: a project added between two refreshes is read on the second.
func TestForgeSyncDirectoryFollowsANewProjectAfterARefresh(t *testing.T) {
	var logs bytes.Buffer
	source := &memorySource{projects: parkList}
	fs, forge := newDirectorySync(source, &logs)

	_ = fs.RefreshAll(context.Background())
	assertRead(t, forge, []string{"gplanchat/park-app"})

	source.answer(append(slices.Clone(parkList), application.ProjectRepository{Project: "shop", Repository: "gplanchat/shop"}), nil)
	_ = fs.RefreshAll(context.Background())

	assertRead(t, forge, []string{"gplanchat/park-app", "gplanchat/shop"})
}

// Scenario « Operator unreachable at start »: no repository read and the failure logged, then the list followed.
func TestForgeSyncDirectoryStartsWithoutTheOperator(t *testing.T) {
	var logs bytes.Buffer
	source := &memorySource{err: &fakeFailure{port: "operator"}}
	fs, forge := newDirectorySync(source, &logs)

	_ = fs.RefreshAll(context.Background())

	assertRead(t, forge, nil)
	if !strings.Contains(logs.String(), "projects not read from the operator") {
		t.Errorf("log = %q; want it to hold %q", logs.String(), "projects not read from the operator")
	}

	source.answer(parkList, nil)
	_ = fs.RefreshAll(context.Background())

	assertRead(t, forge, []string{"gplanchat/park-app"})
}

// Requirement « Run of a project on an external forge »: the pull requests of an external repository are never read.
func TestForgeSyncDirectoryNeverReadsAnExternalRepository(t *testing.T) {
	var logs bytes.Buffer
	fs, forge := newDirectorySync(&memorySource{projects: []application.ProjectRepository{
		{Project: "park", Repository: "gplanchat/park-app"},
		{Project: "app", Repository: "github.com:org/app"},
	}}, &logs)

	_ = fs.RefreshAll(context.Background())

	assertRead(t, forge, []string{"gplanchat/park-app"})
}
