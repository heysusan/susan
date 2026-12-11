package forgejo_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/gplanchat/susan/internal/projects/infrastructure/forgejo"
)

// TestEntries serves the git trees of a repository: the contents API listed a directory in seconds on a large folder, since
// it reads the last commit of each entry, which the trees API does not.
func TestEntries(t *testing.T) {
	trees := map[string]string{
		"main":       `{"tree":[{"path":"openspec","type":"tree","sha":"t-openspec"},{"path":"README.md","type":"blob","sha":"b-readme"},{"path":"broken","type":"tree","sha":"t-broken"}],"truncated":false}`,
		"t-openspec": `{"tree":[{"path":"changes","type":"tree","sha":"t-changes"}],"truncated":false}`,
		"t-changes":  `{"tree":[{"path":"archive","type":"tree","sha":"t-archive"},{"path":"absent","type":"blob","sha":"b-absent"}],"truncated":false}`,
	}
	archivePages := []string{
		`{"tree":[{"path":"2026-12-01-export-csv","type":"tree","sha":"t-1"}],"truncated":true}`,
		`{"tree":[{"path":"2026-12-02-import-xml","type":"tree","sha":"t-2"}],"truncated":false}`,
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "token t" {
			http.Error(w, "bad request", http.StatusBadRequest)
			return
		}
		sha, ok := strings.CutPrefix(r.URL.Path, "/api/v1/repos/gplanchat/susan/git/trees/")
		switch {
		case !ok:
			http.NotFound(w, r)
		case sha == "t-broken":
			w.WriteHeader(http.StatusInternalServerError)
		case sha == "t-archive":
			page, _ := strconv.Atoi(r.URL.Query().Get("page"))
			if page < 1 || page > len(archivePages) {
				http.Error(w, "bad page", http.StatusBadRequest)
				return
			}
			_, _ = w.Write([]byte(archivePages[page-1]))
		case trees[sha] != "":
			_, _ = w.Write([]byte(trees[sha]))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	f := &forgejo.Forge{BaseURL: srv.URL, Token: "t"}
	ctx := context.Background()

	t.Run("a directory lists the names of its entries", func(t *testing.T) {
		names, found, err := f.Entries(ctx, "gplanchat/susan", "main", "openspec/changes/archive")
		want := []string{"2026-12-01-export-csv", "2026-12-02-import-xml"}
		if err != nil || !found || !slices.Equal(names, want) {
			t.Fatalf("names = %v, found = %v, err = %v; want %v", names, found, err, want)
		}
	})

	t.Run("a file where a directory is expected is not found", func(t *testing.T) {
		names, found, err := f.Entries(ctx, "gplanchat/susan", "main", "openspec/changes/absent")
		if err != nil || found || names != nil {
			t.Fatalf("names = %v, found = %v, err = %v", names, found, err)
		}
	})

	t.Run("a missing ref is not found and not an error", func(t *testing.T) {
		names, found, err := f.Entries(ctx, "gplanchat/susan", "gone", "openspec/changes/archive")
		if err != nil || found || names != nil {
			t.Fatalf("names = %v, found = %v, err = %v", names, found, err)
		}
	})

	t.Run("a missing directory is not found and not an error", func(t *testing.T) {
		names, found, err := f.Entries(ctx, "gplanchat/susan", "main", "openspec/missing")
		if err != nil || found || names != nil {
			t.Fatalf("names = %v, found = %v, err = %v", names, found, err)
		}
	})

	t.Run("a server failure is a StatusError", func(t *testing.T) {
		var status *forgejo.StatusError
		if _, _, err := f.Entries(ctx, "gplanchat/susan", "main", "broken"); !errors.As(err, &status) || status.Status != http.StatusInternalServerError {
			t.Fatalf("err = %v, want a StatusError 500", err)
		}
	})
}

func TestBranchURL(t *testing.T) {
	f := &forgejo.Forge{BaseURL: "https://forge.test/"}
	want := "https://forge.test/gplanchat/susan/src/branch/docs/propose-export-csv"
	if got := f.BranchURL("gplanchat/susan", "docs/propose-export-csv"); got != want {
		t.Errorf("got %q, want %q", got, want)
	}
}
