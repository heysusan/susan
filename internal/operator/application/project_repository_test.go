package application_test

import (
	"context"
	"errors"
	"testing"

	"github.com/gplanchat/susan/internal/operator/application"
	"github.com/gplanchat/susan/internal/operator/domain"
)

// Scenario « Repository of another name »: the repository is recorded before the first step.
func TestPrepareRepositoryRecordedBeforeTheSteps(t *testing.T) {
	c := &fakeCluster{}
	_, err := preparer(c, &fakeForge{}).Prepare(context.Background(),
		application.PrepareProject{Name: "park", Repository: "gplanchat/park-app", APIKey: "k"})
	if err != nil {
		t.Fatal(err)
	}
	if c.repositories["park"] != "gplanchat/park-app" || c.writes != 1 {
		t.Fatalf("recorded = %v after %d writes, want park on gplanchat/park-app once", c.repositories, c.writes)
	}
	if c.ensuredAtRecord != 0 {
		t.Errorf("%d steps ensured before the record, want none", c.ensuredAtRecord)
	}
}

// Scenario « Preparation again without repository ».
func TestPrepareRepositoryKeptWithoutRequest(t *testing.T) {
	c := &fakeCluster{exists: true, marked: true, repositories: map[domain.ProjectID]string{"park": "gplanchat/park-app"}}
	f := &fakeForge{}
	p, err := preparer(c, f).Prepare(context.Background(), application.PrepareProject{Name: "park", APIKey: "k"})
	if err != nil {
		t.Fatal(err)
	}
	if !p.Ready() {
		t.Fatalf("steps = %+v, want all done", p.Steps())
	}
	if c.repositories["park"] != "gplanchat/park-app" || c.writes != 0 {
		t.Errorf("recorded = %v after %d writes, want gplanchat/park-app and no write", c.repositories, c.writes)
	}
	if len(f.collaborators) != 1 || f.collaborators[0] != "gplanchat/park-app:nexus-park" {
		t.Errorf("collaborators = %v, want nexus-park on gplanchat/park-app", f.collaborators)
	}
}

// Scenario « Default repository ».
func TestPrepareRepositoryDefaultsToTheOwner(t *testing.T) {
	c := &fakeCluster{}
	if _, err := preparer(c, &fakeForge{}).Prepare(context.Background(), application.PrepareProject{Name: "witness", APIKey: "k"}); err != nil {
		t.Fatal(err)
	}
	if c.repositories["witness"] != "gplanchat/witness" {
		t.Fatalf("recorded = %v, want witness on gplanchat/witness", c.repositories)
	}
}

func assertConflict(t *testing.T, err error) {
	t.Helper()
	var conflict *application.RepositoryConflictError
	if !errors.As(err, &conflict) {
		t.Fatalf("err = %v, want *RepositoryConflictError", err)
	}
	if conflict.Project != "park" || conflict.Recorded != "gplanchat/park-app" || conflict.Requested != "gplanchat/other" {
		t.Errorf("conflict = %+v, want park, gplanchat/park-app, gplanchat/other", *conflict)
	}
}

// Scenario « Conflict ».
func TestPrepareRepositoryConflictWritesNothing(t *testing.T) {
	c := &fakeCluster{exists: true, marked: true, repositories: map[domain.ProjectID]string{"park": "gplanchat/park-app"}}
	f := &fakeForge{}
	_, err := preparer(c, f).Prepare(context.Background(),
		application.PrepareProject{Name: "park", Repository: "gplanchat/other", APIKey: "k"})
	assertConflict(t, err)
	if c.writes != 0 || c.repositories["park"] != "gplanchat/park-app" {
		t.Errorf("recorded = %v after %d writes, want unchanged", c.repositories, c.writes)
	}
	if len(c.ensured) != 0 || len(f.accounts) != 0 || c.secret != nil {
		t.Errorf("steps done: ensured %v, accounts %v, secret %v; want none", c.ensured, f.accounts, c.secret)
	}
}

// Scenario « Conflict », when another preparation records its repository between the read and the record.
func TestPrepareRepositoryRecordedByAnotherPreparation(t *testing.T) {
	c := &fakeCluster{raced: "gplanchat/park-app"}
	f := &fakeForge{}
	_, err := preparer(c, f).Prepare(context.Background(),
		application.PrepareProject{Name: "park", Repository: "gplanchat/other", APIKey: "k"})
	assertConflict(t, err)
	if len(c.ensured) != 0 || len(f.accounts) != 0 || c.secret != nil {
		t.Errorf("steps done: ensured %v, accounts %v, secret %v; want none", c.ensured, f.accounts, c.secret)
	}
}

// Scenario « Project on GitHub ».
func TestPrepareRepositoryExternalAddsNoCollaborator(t *testing.T) {
	c, f := &fakeCluster{}, &fakeForge{}
	p, err := preparer(c, f).Prepare(context.Background(),
		application.PrepareProject{Name: "app", Repository: "github.com:org/app", APIKey: "model-key"})
	if err != nil {
		t.Fatal(err)
	}
	if !p.Ready() {
		t.Fatalf("steps = %+v, want all done", p.Steps())
	}
	if f.added != 0 {
		t.Errorf("AddCollaborator called %d times, want never", f.added)
	}
	if c.secret["forge-user"] != "nexus-app" || c.secret["forge-token"] != "token-value" || c.secret["anthropic-api-key"] != "model-key" {
		t.Errorf("secret = %v, want the account, its token and the key of the model", c.secret)
	}
	if c.repositories["app"] != "github.com:org/app" {
		t.Errorf("recorded = %v, want app on github.com:org/app", c.repositories)
	}
}

// Scenario « Dot segments refused »: nothing is read nor written.
func TestPrepareRepositoryInvalidCreatesNothing(t *testing.T) {
	c := &fakeCluster{}
	_, err := preparer(c, &fakeForge{}).Prepare(context.Background(),
		application.PrepareProject{Name: "park", Repository: "../app", APIKey: "k"})
	var invalid *domain.InvalidRepositoryError
	if !errors.As(err, &invalid) {
		t.Fatalf("err = %v, want *domain.InvalidRepositoryError", err)
	}
	if c.namespaceReads != 0 || c.writes != 0 || len(c.ensured) != 0 || c.secret != nil {
		t.Errorf("namespace read %d times, %d records, ensured %v, secret %v; want nothing", c.namespaceReads, c.writes, c.ensured, c.secret)
	}
}
