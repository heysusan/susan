package forgejo_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gplanchat/susan/internal/projects/infrastructure/forgejo"
)

func filesServer(t *testing.T) (*forgejo.Forge, *string) {
	t.Helper()
	var auth string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		auth = r.Header.Get("Authorization")
		switch r.URL.Path {
		case "/api/v1/repos/o/p/branches/main":
			_, _ = w.Write([]byte(`{"commit":{"id":"ab12cd3"}}`))
		case "/api/v1/repos/o/p/raw/.awf/factory.json":
			if r.URL.Query().Get("ref") != "ab12cd3" {
				http.Error(w, "wrong ref", http.StatusBadRequest)
				return
			}
			_, _ = w.Write([]byte(`{"runtime":{}}`))
		case "/api/v1/repos/o/p/raw/big":
			_, _ = w.Write([]byte(strings.Repeat("a", 1<<20+1)))
		case "/api/v1/repos/o/p/raw/denied":
			w.WriteHeader(http.StatusForbidden)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return &forgejo.Forge{BaseURL: srv.URL, Token: "t0ken"}, &auth
}

func TestTheHeadOfABranchIsAnExactCommit(t *testing.T) {
	f, auth := filesServer(t)
	sha, found, err := f.Commit(context.Background(), "o/p", "main")
	if err != nil || !found || sha != "ab12cd3" {
		t.Fatalf("sha = %q, found = %v, err = %v", sha, found, err)
	}
	if *auth != "token t0ken" {
		t.Errorf("authorization = %q", *auth)
	}
	if _, found, err := f.Commit(context.Background(), "o/p", "nope"); err != nil || found {
		t.Errorf("an unknown branch: found = %v, err = %v", found, err)
	}
}

func TestAFileIsReadAtTheCommitAndAMissingOneIsNotAnError(t *testing.T) {
	f, _ := filesServer(t)
	raw, found, err := f.File(context.Background(), "o/p", "ab12cd3", ".awf/factory.json")
	if err != nil || !found || string(raw) != `{"runtime":{}}` {
		t.Fatalf("raw = %q, found = %v, err = %v", raw, found, err)
	}
	if _, found, err := f.File(context.Background(), "o/p", "ab12cd3", "absent.yaml"); err != nil || found {
		t.Errorf("a missing file: found = %v, err = %v", found, err)
	}
}

func TestAFileTheTokenCannotReadAndAnOversizedOneAreErrors(t *testing.T) {
	f, _ := filesServer(t)
	var status *forgejo.StatusError
	if _, _, err := f.File(context.Background(), "o/p", "ab12cd3", "denied"); !errors.As(err, &status) || status.Status != 403 {
		t.Errorf("err = %v, want a 403", err)
	}
	var large *forgejo.FileTooLargeError
	if _, _, err := f.File(context.Background(), "o/p", "ab12cd3", "big"); !errors.As(err, &large) {
		t.Errorf("err = %v, want FileTooLargeError", err)
	}
}

func TestACloneAddressIsTheRepositoryOnTheServer(t *testing.T) {
	f := &forgejo.Forge{BaseURL: "https://forge.test/"}
	if got := f.CloneURL("o/p"); got != "https://forge.test/o/p.git" {
		t.Errorf("got %q", got)
	}
}
