package operatorclient_test

import (
	"context"
	"errors"
	"testing"

	"github.com/gplanchat/susan/cmd/nexus-dashboard/operatorclient"
	"github.com/gplanchat/susan/cmd/nexus-dashboard/wiring"
	"github.com/gplanchat/susan/internal/operator/application"
)

// files prepares the files of a repository as the test sets it, behind the real handler of the operator.
type files struct {
	repositories
	requested []application.RequestedFile
	author    *application.Identity
	commit    string
	err       error
}

func (f *files) PrepareFiles(_ context.Context, repository string, requested []application.RequestedFile, author *application.Identity) (application.PreparedFiles, error) {
	f.requested, f.author = requested, author
	out := application.PreparedFiles{Repository: repository, Branch: "trunk", Commit: f.commit}
	for _, r := range requested {
		out.Files = append(out.Files, application.SetupFile{Path: r.Path, Action: r.Action})
	}
	return out, f.err
}

var _ wiring.RepositoryFilesPreparer = (*operatorclient.Client)(nil)

func TestTheFilesOfARepositoryAreCommittedByTheOperator(t *testing.T) {
	op := &files{commit: "c0ffee"}
	c := preparationRig(t, op, true)
	got, err := c.PrepareRepositoryFiles(context.Background(), "acme/shop",
		[]wiring.PreparationFile{{Path: ".gitignore", Action: "update"}}, &wiring.Author{Name: "Ada", Email: "ada@example.org"})
	if err != nil || got.Commit != "c0ffee" || got.Branch != "trunk" || len(got.Files) != 1 {
		t.Fatalf("got %+v, %v", got, err)
	}
	if len(op.requested) != 1 || op.requested[0].Path != ".gitignore" || op.author == nil || op.author.Email != "ada@example.org" {
		t.Fatalf("asked %+v %+v", op.requested, op.author)
	}
}

func TestAnOutdatedPreparationIsTyped(t *testing.T) {
	c := preparationRig(t, &files{err: &application.PreparationOutdatedError{}}, true)
	_, err := c.PrepareRepositoryFiles(context.Background(), "acme/shop", nil, nil)
	var stale *wiring.PreparationOutdatedError
	if !errors.As(err, &stale) {
		t.Fatalf("got %v", err)
	}
	if code, title, _ := stale.Refusal(); code != "preparation_outdated" || title == "" {
		t.Fatalf("refusal %q %q", code, title)
	}
}

func TestAnotherRefusalCarriesTheTextOfTheOperator(t *testing.T) {
	c := preparationRig(t, &files{err: &application.RepositorySetupDisabledError{}}, true)
	_, err := c.PrepareRepositoryFiles(context.Background(), "acme/shop", nil, nil)
	var refused interface {
		Refusal() (string, string, string)
	}
	if !errors.As(err, &refused) {
		t.Fatalf("got %v", err)
	}
	if code, title, hint := refused.Refusal(); code != "repository_setup_disabled" || title == "" || hint == "" {
		t.Fatalf("refusal %q %q %q", code, title, hint)
	}
}
