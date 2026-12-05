package forgejo_test

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gplanchat/susan/internal/operator/application"
	"github.com/gplanchat/susan/internal/operator/infrastructure/forgejo"
)

var _ application.RepositorySetup = (*forgejo.Admin)(nil)

const runnerImage = "localhost:32000/nexus/nexus-runner-flow:new"

// contentsForge serves the repository acme/shop, default branch trunk, through the contents API, and records the commits.
type contentsForge struct {
	files   map[string]string // path → content at trunk
	status  int               // answer of the commit; 0: 201
	commits []map[string]any
}

func (f *contentsForge) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Header.Get("Authorization") != "token admin-token" {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	path := strings.TrimPrefix(r.URL.Path, "/api/v1")
	switch {
	case r.Method == http.MethodGet && path == "/user":
		w.Write([]byte(`{"login":"nexus-admin","email":"admin@nexus.invalid","full_name":""}`))
	case r.Method == http.MethodGet && path == "/repos/acme/shop":
		w.Write([]byte(`{"full_name":"acme/shop","default_branch":"trunk"}`))
	case r.Method == http.MethodGet && strings.HasPrefix(path, "/repos/acme/shop/contents/"):
		if r.URL.Query().Get("ref") != "trunk" {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		name := strings.TrimPrefix(path, "/repos/acme/shop/contents/")
		if c, ok := f.files[name]; ok {
			_ = json.NewEncoder(w).Encode(map[string]any{"type": "file", "encoding": "base64", "sha": "sha-" + name, "content": base64.StdEncoding.EncodeToString([]byte(c))})
			return
		}
		var entries []map[string]string
		for p := range f.files {
			if strings.HasPrefix(p, name+"/") {
				entries = append(entries, map[string]string{"type": "file", "path": p})
			}
		}
		if entries == nil {
			http.NotFound(w, r)
			return
		}
		_ = json.NewEncoder(w).Encode(entries)
	case r.Method == http.MethodPost && path == "/repos/acme/shop/contents":
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		f.commits = append(f.commits, body)
		if f.status != 0 {
			w.WriteHeader(f.status)
			return
		}
		w.WriteHeader(http.StatusCreated)
		w.Write([]byte(`{"commit":{"sha":"c0ffee"}}`))
	default:
		http.NotFound(w, r)
	}
}

func setupAdmin(t *testing.T, f *contentsForge) *forgejo.Admin {
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	return &forgejo.Admin{BaseURL: srv.URL, Token: "admin-token", RunnerImage: runnerImage}
}

func almostReady() map[string]string {
	return map[string]string{
		".awf/factory.json":                 `{"runtime": {"files": ["compose.yaml"], "image": "localhost:32000/nexus/nexus-runner-flow:old"}}`,
		"compose.yaml":                      "services: {}\n",
		"openspec/config.yaml":              "schema: spec-driven\n",
		"openspec/specs/a/spec.md":          "x",
		"openspec/changes/archive/.gitkeep": "",
		".gitignore":                        "/.awf/status/\n/.awf/workflow-packs/\n",
		".awf/languages.yaml":               "docs:\n  workflow: free-task\n",
	}
}

func TestPlanSetupReadsTheDefaultBranch(t *testing.T) {
	a := setupAdmin(t, &contentsForge{files: almostReady()})
	plan, err := a.PlanSetup(context.Background(), "acme/shop")
	if err != nil {
		t.Fatal(err)
	}
	if plan.Branch != "trunk" || plan.Repository != "acme/shop" || len(plan.Files) != 1 {
		t.Fatalf("got %+v", plan)
	}
	f := plan.Files[0]
	if f.Path != ".awf/factory.json" || f.Action != "update" || f.SHA != "sha-.awf/factory.json" || !strings.Contains(string(f.Content), runnerImage) {
		t.Fatalf("got %+v", f)
	}
}

func TestCommitSetupSendsOneCommit(t *testing.T) {
	forge := &contentsForge{files: map[string]string{}}
	a := setupAdmin(t, forge)
	plan, err := a.PlanSetup(context.Background(), "acme/shop")
	if err != nil {
		t.Fatal(err)
	}
	sha, err := a.CommitSetup(context.Background(), plan, "chore: x", &application.Identity{Name: "Ada", Email: "ada@example.org"})
	if err != nil || sha != "c0ffee" || len(forge.commits) != 1 {
		t.Fatalf("got %q, %v, %d commits", sha, err, len(forge.commits))
	}
	body := forge.commits[0]
	if body["branch"] != "trunk" || body["message"] != "chore: x" {
		t.Fatalf("got %+v", body)
	}
	if a := body["author"].(map[string]any); a["name"] != "Ada" || a["email"] != "ada@example.org" {
		t.Fatalf("author %+v", a)
	}
	if c := body["committer"].(map[string]any); c["name"] != "nexus-admin" || c["email"] != "admin@nexus.invalid" {
		t.Fatalf("committer %+v", c)
	}
	files := body["files"].([]any)
	if len(files) != len(plan.Files) {
		t.Fatalf("files %+v", files)
	}
	first := files[0].(map[string]any)
	content, _ := base64.StdEncoding.DecodeString(first["content"].(string))
	if first["operation"] != "create" || first["path"] != plan.Files[0].Path || string(content) != string(plan.Files[0].Content) {
		t.Fatalf("file %+v", first)
	}
}

func TestCommitSetupWithoutAuthorIsTheOperator(t *testing.T) {
	forge := &contentsForge{files: almostReady()}
	a := setupAdmin(t, forge)
	plan, _ := a.PlanSetup(context.Background(), "acme/shop")
	if _, err := a.CommitSetup(context.Background(), plan, "m", nil); err != nil {
		t.Fatal(err)
	}
	body := forge.commits[0]
	if a := body["author"].(map[string]any); a["name"] != "nexus-admin" {
		t.Fatalf("author %+v", a)
	}
	if f := body["files"].([]any)[0].(map[string]any); f["operation"] != "update" || f["sha"] != "sha-.awf/factory.json" {
		t.Fatalf("file %+v", f)
	}
}

func TestCommitSetupRefusedForAChangedFileIsOutdated(t *testing.T) {
	forge := &contentsForge{files: almostReady(), status: http.StatusUnprocessableEntity}
	a := setupAdmin(t, forge)
	plan, _ := a.PlanSetup(context.Background(), "acme/shop")
	_, err := a.CommitSetup(context.Background(), plan, "m", nil)
	var stale *application.PreparationOutdatedError
	if !errors.As(err, &stale) {
		t.Fatalf("got %v", err)
	}
}

func TestPlanSetupOfAnUnknownRepository(t *testing.T) {
	a := setupAdmin(t, &contentsForge{})
	_, err := a.PlanSetup(context.Background(), "acme/other")
	var unknown *application.RepositoryUnknownError
	if !errors.As(err, &unknown) {
		t.Fatalf("got %v", err)
	}
}

func TestPlanSetupWithoutRunnerImageIsDisabled(t *testing.T) {
	a := setupAdmin(t, &contentsForge{files: almostReady()})
	a.RunnerImage = ""
	_, err := a.PlanSetup(context.Background(), "acme/shop")
	var off *application.RepositorySetupDisabledError
	if !errors.As(err, &off) {
		t.Fatalf("got %v", err)
	}
}

func TestCommitSetupOnAProtectedBranchSaysSo(t *testing.T) {
	forge := &contentsForge{files: almostReady(), status: http.StatusForbidden}
	a := setupAdmin(t, forge)
	plan, _ := a.PlanSetup(context.Background(), "acme/shop")
	_, err := a.CommitSetup(context.Background(), plan, "m", nil)
	var protected *application.DefaultBranchProtectedError
	if !errors.As(err, &protected) || protected.Branch != "trunk" {
		t.Fatalf("got %v", err)
	}
}
