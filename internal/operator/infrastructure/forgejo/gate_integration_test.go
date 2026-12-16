//go:build integration

package forgejo_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync"
	"testing"

	"github.com/gplanchat/susan/internal/operator/application"
	"github.com/gplanchat/susan/internal/operator/infrastructure/forgejo"
)

// The answers of this server copy those of Forgejo 17.0.1 recorded in task 1.1 (comment at the top of gate.go).

const (
	gateRepo       = "heysusan/susan-dev"
	gateAdminToken = "admin-token-7c1e94"
)

// gateWrite is a write the adapter sent to the protections of the repository.
type gateWrite struct {
	Method string
	Path   string
	Body   map[string]any
}

// gateForgejo holds the repository gateRepo, its default branch and its branch protections.
type gateForgejo struct {
	mu            sync.Mutex
	defaultBranch string
	missing       bool                      // GET /repos/{repo} answers 404
	protections   map[string]map[string]any // by branch, as GET .../branch_protections/{branch} answers
	refuseWrites  bool                      // POST and PATCH answer 422
	writes        []gateWrite
}

func notFound(w http.ResponseWriter) {
	w.WriteHeader(http.StatusNotFound)
	_, _ = w.Write([]byte(`{"message":"The target couldn't be found.","errors":[]}`))
}

func (f *gateForgejo) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if r.Header.Get("Authorization") != "token "+gateAdminToken {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	prefix := "/api/v1/repos/" + gateRepo
	switch {
	case r.Method == http.MethodGet && r.URL.Path == prefix:
		if f.missing {
			notFound(w)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"full_name": gateRepo, "default_branch": f.defaultBranch})
	case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, prefix+"/branch_protections/"):
		p, ok := f.protections[strings.TrimPrefix(r.URL.Path, prefix+"/branch_protections/")]
		if !ok {
			notFound(w)
			return
		}
		_ = json.NewEncoder(w).Encode(p)
	case (r.Method == http.MethodPost && r.URL.Path == prefix+"/branch_protections") ||
		(r.Method == http.MethodPatch && strings.HasPrefix(r.URL.Path, prefix+"/branch_protections/")):
		body := map[string]any{}
		_ = json.NewDecoder(r.Body).Decode(&body)
		f.writes = append(f.writes, gateWrite{Method: r.Method, Path: r.URL.Path, Body: body})
		if f.refuseWrites {
			w.WriteHeader(http.StatusUnprocessableEntity)
			_, _ = w.Write([]byte(`{"message":"[]: rule name is required","errors":[]}`))
			return
		}
		branch, _ := body["rule_name"].(string)
		if r.Method == http.MethodPatch {
			branch = strings.TrimPrefix(r.URL.Path, prefix+"/branch_protections/")
		}
		f.protections[branch] = protection(branch, body)
		if r.Method == http.MethodPost {
			w.WriteHeader(http.StatusCreated)
		}
		_ = json.NewEncoder(w).Encode(f.protections[branch])
	default:
		notFound(w)
	}
}

// protection is the whole protection that Forgejo 17.0.1 answers for the values sent.
func protection(branch string, values map[string]any) map[string]any {
	p := map[string]any{
		"branch_name": branch, "rule_name": branch, "push_whitelist_teams": []any{}, "merge_whitelist_teams": []any{},
		"status_check_contexts": nil, "approvals_whitelist_username": []any{}, "protected_file_patterns": "",
		"created_at": "2026-12-16T09:12:40Z", "updated_at": "2026-12-16T09:12:40Z",
	}
	for k, v := range values {
		if k != "rule_name" {
			p[k] = v
		}
	}
	return p
}

// wantProtection is the body of design D5 for main with nexus-gate as the only merger, admin field of task 1.1 included.
func wantProtection(merger string) map[string]any {
	return map[string]any{
		"rule_name": "main", "enable_push": true, "enable_push_whitelist": true, "push_whitelist_usernames": []any{},
		"enable_merge_whitelist": true, "merge_whitelist_usernames": []any{merger}, "block_on_outdated_branch": false,
		"apply_to_admins": true,
	}
}

func gateForge(t *testing.T, f *gateForgejo) *forgejo.Admin {
	t.Helper()
	if f.protections == nil {
		f.protections = map[string]map[string]any{}
	}
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	return &forgejo.Admin{BaseURL: srv.URL, Token: gateAdminToken}
}

// Spec branch-merge « Gate account on the forge », scenario « Start of the operator », on the side of the forge.
func TestGateForgeProtectBranch(t *testing.T) {
	protectionsPath := "/api/v1/repos/" + gateRepo + "/branch_protections"

	t.Run("an absent protection is created with the body of the gate, admin field included", func(t *testing.T) {
		fake := &gateForgejo{}
		a := gateForge(t, fake)
		if err := a.ProtectBranch(context.Background(), gateRepo, "main", "nexus-gate"); err != nil {
			t.Fatal(err)
		}
		want := []gateWrite{{Method: http.MethodPost, Path: protectionsPath, Body: wantProtection("nexus-gate")}}
		if !reflect.DeepEqual(fake.writes, want) {
			t.Fatalf("writes = %#v, want %#v", fake.writes, want)
		}
	})

	t.Run("a protection with another merger is patched", func(t *testing.T) {
		fake := &gateForgejo{protections: map[string]map[string]any{"main": protection("main", wantProtection("nexus-park"))}}
		a := gateForge(t, fake)
		if err := a.ProtectBranch(context.Background(), gateRepo, "main", "nexus-gate"); err != nil {
			t.Fatal(err)
		}
		want := []gateWrite{{Method: http.MethodPatch, Path: protectionsPath + "/main", Body: wantProtection("nexus-gate")}}
		if !reflect.DeepEqual(fake.writes, want) {
			t.Fatalf("writes = %#v, want %#v", fake.writes, want)
		}
	})

	t.Run("the same protection is not written again", func(t *testing.T) {
		fake := &gateForgejo{protections: map[string]map[string]any{"main": protection("main", wantProtection("nexus-gate"))}}
		a := gateForge(t, fake)
		if err := a.ProtectBranch(context.Background(), gateRepo, "main", "nexus-gate"); err != nil {
			t.Fatal(err)
		}
		if len(fake.writes) != 0 {
			t.Fatalf("writes = %#v, want none", fake.writes)
		}
	})

	t.Run("a refusal of the forge names no token", func(t *testing.T) {
		fake := &gateForgejo{refuseWrites: true}
		a := gateForge(t, fake)
		err := a.ProtectBranch(context.Background(), gateRepo, "main", "nexus-gate")
		if err == nil {
			t.Fatal("err = nil, want the refusal of the forge")
		}
		var status *application.ForgeStatusError
		if !errors.As(err, &status) || status.Status != http.StatusUnprocessableEntity {
			t.Errorf("err = %v, want *ForgeStatusError 422", err)
		}
		for e := err; e != nil; e = errors.Unwrap(e) {
			if strings.Contains(e.Error(), gateAdminToken) {
				t.Fatalf("an error of the chain names the token: %q", e.Error())
			}
		}
	})
}

// Spec branch-merge « Gate account on the forge »: the gate protects the default branch that the forge names.
func TestGateForgeDefaultBranch(t *testing.T) {
	t.Run("default_branch main gives main", func(t *testing.T) {
		a := gateForge(t, &gateForgejo{defaultBranch: "main"})
		got, err := a.DefaultBranch(context.Background(), gateRepo)
		if err != nil || got != "main" {
			t.Fatalf("DefaultBranch = %q, %v, want main", got, err)
		}
	})

	for name, fake := range map[string]*gateForgejo{
		"an empty default_branch gives DefaultBranchMissingError": {defaultBranch: ""},
		"a 404 gives DefaultBranchMissingError":                   {missing: true},
	} {
		t.Run(name, func(t *testing.T) {
			a := gateForge(t, fake)
			got, err := a.DefaultBranch(context.Background(), gateRepo)
			var missing *application.DefaultBranchMissingError
			if !errors.As(err, &missing) {
				t.Fatalf("DefaultBranch = %q, %v, want *DefaultBranchMissingError", got, err)
			}
			if missing.Repository != gateRepo {
				t.Errorf("Repository = %q, want %q", missing.Repository, gateRepo)
			}
		})
	}
}
