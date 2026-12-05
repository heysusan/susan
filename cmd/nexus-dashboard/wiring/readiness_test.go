package wiring_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/gplanchat/susan/cmd/nexus-dashboard/wiring"
	"github.com/gplanchat/susan/internal/projects/infrastructure/forgejo"
	"github.com/gplanchat/susan/internal/repoprep"
)

const runnerImage = "localhost:32000/nexus/nexus-runner-flow:new"

// readinessFiles is the repository acme/shop, default branch trunk at commit c1.
type readinessFiles struct {
	files  map[string]string
	err    error
	asked  []string
	branch string
}

func (r *readinessFiles) DefaultBranch(_ context.Context, repository string) (string, bool, error) {
	if r.err != nil {
		return "", false, r.err
	}
	return "trunk", repository == "acme/shop", nil
}

func (r *readinessFiles) Commit(_ context.Context, _, branch string) (string, bool, error) {
	r.branch = branch
	return "c1", true, nil
}

func (r *readinessFiles) File(_ context.Context, _, ref, path string) ([]byte, bool, error) {
	r.asked = append(r.asked, ref+":"+path)
	c, ok := r.files[path]
	return []byte(c), ok, nil
}

func (r *readinessFiles) Entries(_ context.Context, _, ref, dir string) ([]string, bool, error) {
	r.asked = append(r.asked, ref+":"+dir+"/")
	var names []string
	for p := range r.files {
		if rest, ok := strings.CutPrefix(p, dir+"/"); ok {
			names = append(names, rest)
		}
	}
	return names, names != nil, nil
}

type fakeOperatorFiles struct {
	files  []wiring.PreparationFile
	author *wiring.Author
	err    error
}

func (f *fakeOperatorFiles) PrepareRepositoryFiles(_ context.Context, repository string, files []wiring.PreparationFile, author *wiring.Author) (wiring.PreparationResult, error) {
	f.files, f.author = files, author
	return wiring.PreparationResult{Branch: "trunk", Commit: "c0ffee", Files: files}, f.err
}

func TestReadinessReadsTheDefaultBranchAtOneCommit(t *testing.T) {
	files := &readinessFiles{files: map[string]string{".gitignore": "/.awf/status/\n"}}
	r := wiring.RepositoryReadiness{Files: files, Image: runnerImage}
	got, err := r.Readiness(context.Background(), "acme/shop")
	if err != nil {
		t.Fatal(err)
	}
	if got.Branch != "trunk" || files.branch != "trunk" || got.Result.Ready() || len(got.Result.Checks) != 5 {
		t.Fatalf("got %+v", got)
	}
	for _, a := range files.asked {
		if !strings.HasPrefix(a, "c1:") {
			t.Fatalf("read %s off the commit", a)
		}
	}
}

func TestReadinessOfAnUnknownRepositoryIsUnreadable(t *testing.T) {
	_, err := wiring.RepositoryReadiness{Files: &readinessFiles{}, Image: runnerImage}.Readiness(context.Background(), "acme/other")
	var unreadable *wiring.RepositoryUnreadableError
	if !errors.As(err, &unreadable) {
		t.Fatalf("got %v", err)
	}
	if _, title, hint := unreadable.Refusal(); title == "" || hint == "" || strings.Contains(title, "«  »") {
		t.Fatalf("refusal %q %q", title, hint)
	}
}

func TestReadinessWithoutRunnerImageIsUnavailable(t *testing.T) {
	_, err := wiring.RepositoryReadiness{Files: &readinessFiles{}}.Readiness(context.Background(), "acme/shop")
	var off *wiring.ReadinessUnavailableError
	if !errors.As(err, &off) {
		t.Fatalf("got %v", err)
	}
}

func TestReadinessOfAForgeThatDeniesTheDashboard(t *testing.T) {
	_, err := wiring.RepositoryReadiness{Files: &readinessFiles{err: &forgejo.StatusError{Status: 403}}, Image: runnerImage}.Readiness(context.Background(), "acme/shop")
	var denied *wiring.ForgeAccessDeniedError
	if !errors.As(err, &denied) {
		t.Fatalf("got %v", err)
	}
}

func TestPrepareForwardsTheConfirmedFilesAndTheAuthor(t *testing.T) {
	op := &fakeOperatorFiles{}
	r := wiring.RepositoryReadiness{Operator: op, Image: runnerImage}
	files := []wiring.PreparationFile{{Path: repoprep.GitignorePath, Action: "update"}}
	got, err := r.Prepare(context.Background(), "acme/shop", files, &wiring.Author{Name: "Ada", Email: "ada@example.org"})
	if err != nil || got.Commit != "c0ffee" || len(op.files) != 1 || op.author.Name != "Ada" {
		t.Fatalf("got %+v %v", got, err)
	}
}
