package forgejo_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"

	"github.com/gplanchat/susan/internal/projects/infrastructure/forgejo"
)

func TestEntries(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "token t" || r.URL.Query().Get("ref") != "main" {
			http.Error(w, "bad request", http.StatusBadRequest)
			return
		}
		switch r.URL.Path {
		case "/api/v1/repos/gplanchat/susan/contents/openspec/changes/archive":
			_, _ = w.Write([]byte(`[{"name":"2026-12-01-export-csv","type":"dir"},{"name":"2026-12-02-import-xml","type":"dir"}]`))
		case "/api/v1/repos/gplanchat/susan/contents/broken":
			w.WriteHeader(http.StatusInternalServerError)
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

	t.Run("a missing directory is not found and not an error", func(t *testing.T) {
		names, found, err := f.Entries(ctx, "gplanchat/susan", "main", "openspec/changes/absent")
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
