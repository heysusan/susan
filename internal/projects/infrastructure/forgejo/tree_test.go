package forgejo_test

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/gplanchat/susan/internal/projects/infrastructure/forgejo"
)

func treeServer(t *testing.T) (*forgejo.Forge, *[]string) {
	t.Helper()
	var refs []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		refs = append(refs, r.URL.Query().Get("ref"))
		if r.Header.Get("Authorization") != "token t0ken" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		switch r.URL.Path {
		case "/api/v1/repos/o/p/contents/openspec/changes/add-auth":
			_, _ = w.Write([]byte(`[
				{"name":".openspec.yaml","path":"openspec/changes/add-auth/.openspec.yaml","type":"file"},
				{"name":"proposal.md","path":"openspec/changes/add-auth/proposal.md","type":"file"},
				{"name":"link","path":"openspec/changes/add-auth/link","type":"symlink"},
				{"name":"specs","path":"openspec/changes/add-auth/specs","type":"dir"}]`))
		case "/api/v1/repos/o/p/contents/openspec/changes/add-auth/specs":
			_, _ = w.Write([]byte(`[{"name":"auth","path":"openspec/changes/add-auth/specs/auth","type":"dir"}]`))
		case "/api/v1/repos/o/p/contents/openspec/changes/add-auth/specs/auth":
			_, _ = w.Write([]byte(`[{"name":"spec.md","path":"openspec/changes/add-auth/specs/auth/spec.md","type":"file"}]`))
		case "/api/v1/repos/o/p/contents/openspec/changes/huge":
			entries := make([]string, 0, 501)
			for i := range 501 {
				entries = append(entries, fmt.Sprintf(`{"name":"f%d","path":"openspec/changes/huge/f%d","type":"file"}`, i, i))
			}
			_, _ = w.Write([]byte("[" + strings.Join(entries, ",") + "]"))
		case "/api/v1/repos/o/p/contents/denied":
			w.WriteHeader(http.StatusForbidden)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return &forgejo.Forge{BaseURL: srv.URL, Token: "t0ken"}, &refs
}

func TestATreeListsEveryFileUnderADirectoryAtTheRef(t *testing.T) {
	f, refs := treeServer(t)

	paths, found, err := f.Tree(context.Background(), "o/p", "c1", "openspec/changes/add-auth")

	want := []string{"openspec/changes/add-auth/.openspec.yaml", "openspec/changes/add-auth/proposal.md", "openspec/changes/add-auth/specs/auth/spec.md"}
	if err != nil || !found || !slices.Equal(paths, want) {
		t.Fatalf("paths %q, found %v, error %v", paths, found, err)
	}
	for _, ref := range *refs {
		if ref != "c1" {
			t.Errorf("a directory is read at %q, want c1", ref)
		}
	}
}

func TestAMissingDirectoryIsNotFoundWithoutError(t *testing.T) {
	f, _ := treeServer(t)

	paths, found, err := f.Tree(context.Background(), "o/p", "c1", "openspec/changes/absent")

	if err != nil || found || paths != nil {
		t.Fatalf("paths %q, found %v, error %v", paths, found, err)
	}
}

func TestATreeTheTokenCannotReadOrTooLargeIsAnError(t *testing.T) {
	f, _ := treeServer(t)

	_, _, err := f.Tree(context.Background(), "o/p", "c1", "denied")
	var status *forgejo.StatusError
	if !errors.As(err, &status) || status.Status != http.StatusForbidden {
		t.Errorf("denied: %v", err)
	}

	_, _, err = f.Tree(context.Background(), "o/p", "c1", "openspec/changes/huge")
	var large *forgejo.TreeTooLargeError
	if !errors.As(err, &large) || large.Dir != "openspec/changes/huge" {
		t.Errorf("huge: %v", err)
	}
}
