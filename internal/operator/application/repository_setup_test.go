package application_test

import (
	"context"
	"errors"
	"testing"

	"github.com/gplanchat/susan/internal/operator/application"
)

type fakeSetup struct {
	plan      application.SetupPlan
	planErr   error
	committed []application.SetupPlan
	author    *application.Identity
	message   string
}

func (f *fakeSetup) PlanSetup(_ context.Context, repository string) (application.SetupPlan, error) {
	p := f.plan
	p.Repository = repository
	return p, f.planErr
}

func (f *fakeSetup) CommitSetup(_ context.Context, plan application.SetupPlan, message string, author *application.Identity) (string, error) {
	f.committed = append(f.committed, plan)
	f.author, f.message = author, message
	return "c0ffee", nil
}

func plan(files ...application.SetupFile) application.SetupPlan {
	return application.SetupPlan{Branch: "main", Files: files}
}

var (
	factory = application.SetupFile{Path: ".awf/factory.json", Action: "update", Content: []byte(`{"runtime":{}}`), SHA: "1"}
	ignore  = application.SetupFile{Path: ".gitignore", Action: "create", Content: []byte("/.awf/status/\n")}
)

func TestPrepareFilesCommitsTheRecomputedPlan(t *testing.T) {
	setup := &fakeSetup{plan: plan(factory, ignore)}
	p := &application.Preparer{Setup: setup}
	author := &application.Identity{Name: "Ada", Email: "ada@example.org"}
	// The caller's list names files only; the contents are the recomputed ones.
	got, err := p.PrepareFiles(context.Background(), "acme/shop", []application.RequestedFile{
		{Path: ".gitignore", Action: "create"}, {Path: ".awf/factory.json", Action: "update"},
	}, author)
	if err != nil {
		t.Fatal(err)
	}
	if got.Commit != "c0ffee" || len(got.Files) != 2 || len(setup.committed) != 1 {
		t.Fatalf("got %+v", got)
	}
	if string(setup.committed[0].Files[0].Content) != `{"runtime":{}}` || setup.author != author {
		t.Fatalf("committed %+v", setup.committed)
	}
	if setup.message != "chore(susan): prepare the repository for the change cycle" {
		t.Fatalf("message %q", setup.message)
	}
}

func TestPrepareFilesWithNothingToDoCommitsNothing(t *testing.T) {
	setup := &fakeSetup{plan: plan()}
	got, err := (&application.Preparer{Setup: setup}).PrepareFiles(context.Background(), "acme/shop", nil, nil)
	if err != nil || got.Commit != "" || len(setup.committed) != 0 {
		t.Fatalf("got %+v, %v", got, err)
	}
}

func TestPrepareFilesRefusesAListOtherThanThePlan(t *testing.T) {
	for name, requested := range map[string][]application.RequestedFile{
		"missing file": {{Path: ".gitignore", Action: "create"}},
		"other action": {{Path: ".gitignore", Action: "update"}, {Path: ".awf/factory.json", Action: "update"}},
		"extra file":   {{Path: ".gitignore", Action: "create"}, {Path: ".awf/factory.json", Action: "update"}, {Path: "x", Action: "create"}},
	} {
		t.Run(name, func(t *testing.T) {
			setup := &fakeSetup{plan: plan(factory, ignore)}
			_, err := (&application.Preparer{Setup: setup}).PrepareFiles(context.Background(), "acme/shop", requested, nil)
			var stale *application.PreparationOutdatedError
			if !errors.As(err, &stale) || len(setup.committed) != 0 {
				t.Fatalf("got %v, committed %d", err, len(setup.committed))
			}
		})
	}
}

func TestPrepareFilesRefusesAnExternalRepository(t *testing.T) {
	setup := &fakeSetup{plan: plan(ignore)}
	_, err := (&application.Preparer{Setup: setup}).PrepareFiles(context.Background(), "github.com:acme/shop", nil, nil)
	var external *application.RepositoryExternalError
	if !errors.As(err, &external) || len(setup.committed) != 0 {
		t.Fatalf("got %v", err)
	}
}

func TestPrepareFilesRefusesAnInvalidAuthor(t *testing.T) {
	setup := &fakeSetup{plan: plan(ignore)}
	_, err := (&application.Preparer{Setup: setup}).PrepareFiles(context.Background(), "acme/shop",
		[]application.RequestedFile{{Path: ".gitignore", Action: "create"}}, &application.Identity{Name: "Ada\nEve", Email: "ada@example.org"})
	var invalid *application.InvalidAuthorError
	if !errors.As(err, &invalid) || len(setup.committed) != 0 {
		t.Fatalf("got %v", err)
	}
}

func TestPrepareFilesWithoutSetupIsDisabled(t *testing.T) {
	_, err := (&application.Preparer{}).PrepareFiles(context.Background(), "acme/shop", nil, nil)
	var off *application.RepositorySetupDisabledError
	if !errors.As(err, &off) {
		t.Fatalf("got %v", err)
	}
}
