package forgejo_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"
	"time"

	"github.com/gplanchat/susan/internal/projects/application"
	"github.com/gplanchat/susan/internal/projects/infrastructure/forgejo"
)

// pagedFake serves a bare JSON array at path, paged by limit and page as Forgejo pages its lists, and records the queries.
func pagedFake(t *testing.T, path string, items []map[string]any, status int) (*httptest.Server, *[]string) {
	t.Helper()
	var seen []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != path {
			http.NotFound(w, r)
			return
		}
		seen = append(seen, r.URL.RawQuery+" "+r.Header.Get("Authorization"))
		if status != 0 {
			w.WriteHeader(status)
			return
		}
		page, _ := strconv.Atoi(r.URL.Query().Get("page"))
		limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
		from, to := min((page-1)*limit, len(items)), min(page*limit, len(items))
		_ = json.NewEncoder(w).Encode(items[from:to])
	}))
	t.Cleanup(srv.Close)
	return srv, &seen
}

func TestMilestonesListsOpenAndClosedOnesOfEveryPage(t *testing.T) {
	var items []map[string]any
	for i := range 55 {
		items = append(items, map[string]any{"id": i + 1, "title": "M" + strconv.Itoa(i+1), "state": "open", "due_on": nil})
	}
	items[0]["due_on"], items[1]["state"] = "2026-12-15T23:59:59Z", "closed"
	srv, seen := pagedFake(t, "/api/v1/repos/acme/site/milestones", items, 0)
	forge := &forgejo.Forge{BaseURL: srv.URL, Token: "read-token"}

	got, err := forge.Milestones(context.Background(), "acme/site")
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 55 {
		t.Fatalf("%d milestones, want 55", len(got))
	}
	want := application.ForgeMilestone{ID: 1, Title: "M1", DueOn: time.Date(2026, 12, 15, 23, 59, 59, 0, time.UTC)}
	if !got[0].DueOn.Equal(want.DueOn) || got[0].ID != want.ID || got[0].Title != want.Title || got[0].Closed {
		t.Errorf("milestone 1: %+v, want %+v", got[0], want)
	}
	if !got[1].Closed || !got[2].DueOn.IsZero() {
		t.Errorf("milestones 2 and 3: %+v %+v", got[1], got[2])
	}
	if (*seen)[0] != "limit=50&page=1&state=all token read-token" || len(*seen) != 2 {
		t.Errorf("requests %v", *seen)
	}
}

func TestMilestonesFailsWithTheStatusOfTheForge(t *testing.T) {
	srv, _ := pagedFake(t, "/api/v1/repos/acme/site/milestones", nil, http.StatusForbidden)
	_, err := (&forgejo.Forge{BaseURL: srv.URL, Token: "t"}).Milestones(context.Background(), "acme/site")
	var status *forgejo.StatusError
	if !errors.As(err, &status) || status.Status != http.StatusForbidden {
		t.Fatalf("error %v, want a StatusError 403", err)
	}
}

func TestOrganizationsListsTheNamesOfEveryPage(t *testing.T) {
	var items []map[string]any
	for i := range 51 {
		items = append(items, map[string]any{"id": i, "username": "org-" + strconv.Itoa(i), "name": "old-" + strconv.Itoa(i)})
	}
	items[50] = map[string]any{"id": 50, "name": "only-name"}
	srv, _ := pagedFake(t, "/api/v1/orgs", items, 0)

	got, err := (&forgejo.Forge{BaseURL: srv.URL, Token: "t"}).Organizations(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 51 || got[0] != "org-0" || got[50] != "only-name" {
		t.Fatalf("organizations %v", got)
	}
}

func TestRepositoriesReadTheirLastUpdate(t *testing.T) {
	repo := repoJSON("acme", "site")
	repo["updated_at"] = "2026-11-29T10:00:00Z"
	srv, _ := searchFake(t, []map[string]any{repo}, 0)
	got, err := (&forgejo.Forge{BaseURL: srv.URL, Token: "t"}).Repositories(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if want := time.Date(2026, 11, 29, 10, 0, 0, 0, time.UTC); len(got) != 1 || !got[0].UpdatedAt.Equal(want) {
		t.Fatalf("repositories %+v", got)
	}
}
