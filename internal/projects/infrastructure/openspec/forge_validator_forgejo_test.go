package openspec_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/gplanchat/susan/internal/projects/infrastructure/forgejo"
	"github.com/gplanchat/susan/internal/projects/infrastructure/openspec"
)

// The validator on the Forgejo adapter, over the API v1 of a fake Forgejo: the head of main, the contents of the folders and
// the raw files, all read at the head commit.
func TestTheChangeIsValidatedOnTheFilesTheForgejoAdapterReads(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/repos/acme/web/branches/main" && r.URL.Query().Get("ref") != "c1" {
			http.Error(w, "wrong ref", http.StatusBadRequest)
			return
		}
		switch r.URL.Path {
		case "/api/v1/repos/acme/web/branches/main":
			_, _ = w.Write([]byte(`{"commit":{"id":"c1"}}`))
		case "/api/v1/repos/acme/web/contents/openspec/changes/add-auth":
			_, _ = w.Write([]byte(`[{"name":"proposal.md","path":"openspec/changes/add-auth/proposal.md","type":"file"},
				{"name":"specs","path":"openspec/changes/add-auth/specs","type":"dir"}]`))
		case "/api/v1/repos/acme/web/contents/openspec/changes/add-auth/specs":
			_, _ = w.Write([]byte(`[{"name":"auth","path":"openspec/changes/add-auth/specs/auth","type":"dir"}]`))
		case "/api/v1/repos/acme/web/contents/openspec/changes/add-auth/specs/auth":
			_, _ = w.Write([]byte(`[{"name":"spec.md","path":"openspec/changes/add-auth/specs/auth/spec.md","type":"file"}]`))
		case "/api/v1/repos/acme/web/raw/openspec/changes/add-auth/proposal.md",
			"/api/v1/repos/acme/web/raw/openspec/changes/add-auth/specs/auth/spec.md",
			"/api/v1/repos/acme/web/raw/openspec/specs/auth/spec.md":
			_, _ = w.Write([]byte("x\n"))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	binary, record := treeBinary(t, "exit 0")
	var files openspec.ForgeFiles = &forgejo.Forge{BaseURL: srv.URL, Token: "t0ken"}

	ok, err := (&openspec.ForgeValidator{Files: files, Branch: "main", Binary: binary}).Valid(context.Background(), "acme/web", "add-auth")

	if err != nil || !ok {
		t.Fatalf("valid %v, error %v", ok, err)
	}
	raw, _ := os.ReadFile(record)
	lines := strings.Split(strings.TrimSpace(string(raw)), "\n")
	want := []string{"validate", "add-auth", "--strict",
		"./openspec/changes/add-auth/proposal.md", "./openspec/changes/add-auth/specs/auth/spec.md", "./openspec/specs/auth/spec.md"}
	if !slices.Equal(lines[1:], want) {
		t.Errorf("call and tree %q, want %q", lines[1:], want)
	}
}
