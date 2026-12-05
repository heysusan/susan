package forgejo_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"

	"github.com/gplanchat/susan/internal/projects/application"
	"github.com/gplanchat/susan/internal/projects/infrastructure/forgejo"
)

// branchServer serves the repository o/r with 51 branches (two pages), and the comparison of main with test/smoke-1.
func branchServer(t *testing.T, empty bool) (*httptest.Server, *[]string) {
	t.Helper()
	var compared []string
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/v1/repos/o/r", func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"full_name": "o/r", "default_branch": "trunk", "empty": empty})
	})
	mux.HandleFunc("GET /api/v1/repos/o/r/branches", func(w http.ResponseWriter, r *http.Request) {
		if empty {
			http.NotFound(w, r)
			return
		}
		page, _ := strconv.Atoi(r.URL.Query().Get("page"))
		var batch []map[string]any
		for i := (page - 1) * 50; i < 51 && i < page*50; i++ {
			batch = append(batch, map[string]any{"name": fmt.Sprintf("test/smoke-%d", i), "commit": map[string]any{"id": fmt.Sprintf("sha%d", i)}})
		}
		_ = json.NewEncoder(w).Encode(batch)
	})
	mux.HandleFunc("GET /api/v1/repos/o/r/compare/{basehead...}", func(w http.ResponseWriter, r *http.Request) {
		compared = append(compared, r.PathValue("basehead")+"?"+r.URL.RawQuery)
		if r.PathValue("basehead") != "trunk...test/smoke-1" {
			http.NotFound(w, r)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"total_commits": 3, "commits": []any{}})
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv, &compared
}

func TestBranchesListsTheHeadsAndTheDefaultBranch(t *testing.T) {
	srv, _ := branchServer(t, false)
	f := &forgejo.Forge{BaseURL: srv.URL}

	got, err := f.Branches(context.Background(), "o/r")
	if err != nil {
		t.Fatal(err)
	}
	if got.Default != "trunk" || len(got.Heads) != 51 || got.Heads["test/smoke-50"] != "sha50" {
		t.Fatalf("got default %q and %d heads (test/smoke-50 = %q)", got.Default, len(got.Heads), got.Heads["test/smoke-50"])
	}
}

func TestBranchesOfAnEmptyRepositoryAreNone(t *testing.T) {
	srv, _ := branchServer(t, true)
	f := &forgejo.Forge{BaseURL: srv.URL}

	got, err := f.Branches(context.Background(), "o/r")
	if err != nil || len(got.Heads) != 0 {
		t.Fatalf("got %v, %v; want no branch and no error", got.Heads, err)
	}
}

func TestAheadCountsTheCommitsOfTheBranchNotInTheBase(t *testing.T) {
	srv, compared := branchServer(t, false)
	f := &forgejo.Forge{BaseURL: srv.URL}

	n, err := f.Ahead(context.Background(), "o/r", "trunk", "test/smoke-1")
	if err != nil || n != 3 {
		t.Fatalf("got %d, %v; want 3", n, err)
	}
	if want := "trunk...test/smoke-1?files=false&verification=false"; len(*compared) != 1 || (*compared)[0] != want {
		t.Fatalf("compared %v, want [%s]", *compared, want)
	}
	_, err = f.Ahead(context.Background(), "o/r", "trunk", "gone/branch")
	var status *forgejo.StatusError
	if !errors.As(err, &status) || status.Status != http.StatusNotFound {
		t.Fatalf("err = %v, want a StatusError 404", err)
	}
}

var _ application.BranchReader = (*forgejo.Forge)(nil)

func TestBranchURLUsesThePublicAddressOfTheForge(t *testing.T) {
	f := &forgejo.Forge{BaseURL: "http://forgejo.ns.svc:3000", PublicURL: "https://forgejo.example/"}
	if got, want := f.BranchURL("o/r", "test/smoke"), "https://forgejo.example/o/r/src/branch/test/smoke"; got != want {
		t.Errorf("got %q, want %q", got, want)
	}
	env := map[string]string{"FORGEJO_URL": "http://in", "FORGEJO_TOKEN": "t", "FORGEJO_WEBHOOK_SECRET": "s", "NEXUS_DASHBOARD_FORGE_PUBLIC_URL": "https://out"}
	g, err := forgejo.FromEnv(func(k string) string { return env[k] })
	if err != nil || g.PublicURL != "https://out" {
		t.Fatalf("FromEnv: %+v, %v", g, err)
	}
}
