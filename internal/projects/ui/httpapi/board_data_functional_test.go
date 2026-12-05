package httpapi_test

import (
	"context"
	"encoding/json"
	"log/slog"
	"maps"
	"testing"
	"time"

	"github.com/gplanchat/susan/internal/projects/application"
	"github.com/gplanchat/susan/internal/projects/domain"
)

type forgeStub struct{}

func (forgeStub) Repositories(context.Context) ([]application.ForgeRepository, error) {
	return []application.ForgeRepository{
		{Owner: "acme", Name: "site", FullName: "acme/site"},
		{Owner: "gregory", Name: "notes", FullName: "gregory/notes"},
	}, nil
}

func (forgeStub) Milestones(_ context.Context, repository string) ([]application.ForgeMilestone, error) {
	if repository != "acme/site" {
		return nil, nil
	}
	return []application.ForgeMilestone{
		{ID: 1, Title: "Launch", DueOn: now.Add(-time.Hour)},
		{ID: 2, Title: "Later"},
	}, nil
}

func (forgeStub) Organizations(context.Context) ([]string, error) { return []string{"acme"}, nil }

// boardDataRig is a rig whose service reads a catalog with acme/site and gregory/notes, and keeps favorites.
func boardDataRig(t *testing.T) *rig {
	t.Helper()
	r := newRig(t)
	catalog := &application.RepositoryCatalog{
		Lister: forgeStub{}, Milestones: forgeStub{}, Organizations: forgeStub{}, Now: func() time.Time { return now },
		Log: slog.New(slog.DiscardHandler),
	}
	if err := catalog.Refresh(context.Background()); err != nil {
		t.Fatal(err)
	}
	r.svc.Catalog, r.svc.Favorites = catalog, r.store.Favorites()
	for _, i := range []struct {
		id, project string
		p           domain.Priority
	}{{"s1", "acme/site", domain.P1}, {"s2", "acme/site", domain.P3}, {"n1", "gregory/notes", domain.P1}, {"o1", "other/x", domain.P1}} {
		item, err := domain.NewItem(domain.ItemSpec{
			ID: domain.ItemID(i.id), Type: domain.Task, Title: i.id, Priority: i.p, Project: i.project,
			Creator: domain.Creator{Kind: domain.Human, Name: "gregory"},
		})
		if err != nil {
			t.Fatal(err)
		}
		_ = r.store.Items().Save(context.Background(), item)
	}
	return r
}

func itemIDs(t *testing.T, body []byte) []string {
	t.Helper()
	var list struct {
		Items []struct {
			ID string `json:"id"`
		} `json:"items"`
	}
	if err := json.Unmarshal(body, &list); err != nil {
		t.Fatalf("body is not an item list: %s", body)
	}
	var out []string
	for _, i := range list.Items {
		out = append(out, i.ID)
	}
	return out
}

func TestTheItemsAreFilteredAndPagedByTheQuery(t *testing.T) {
	r := boardDataRig(t)

	status, body, _ := r.do(t, "GET", "/items?client=ACME&client=gregory&priority=P1", nil)
	if status != 200 {
		t.Fatalf("%d %s", status, body)
	}
	if got := itemIDs(t, body); len(got) != 2 || got[0] != "n1" || got[1] != "s1" {
		t.Errorf("items %v, want [n1 s1]", got)
	}
	s1 := listedItem(t, body, "s1")
	if s1["client"] != "acme" || s1["repository"] != "acme/site" {
		t.Errorf("client %v, repository %v", s1["client"], s1["repository"])
	}

	if status, body, _ = r.do(t, "GET", "/items?repository=acme/site&milestone=none", nil); status != 200 || len(itemIDs(t, body)) != 2 {
		t.Errorf("repository and milestone none: %d %s", status, body)
	}

	status, body, _ = r.do(t, "GET", "/items?limit=2", nil)
	page := objectOf(t, body)
	cursor, _ := page["nextCursor"].(string)
	if status != 200 || len(itemIDs(t, body)) != 2 || cursor == "" {
		t.Fatalf("first page: %d %s", status, body)
	}
	if status, body, _ = r.do(t, "GET", "/items?limit=2&cursor="+cursor, nil); status != 200 || len(itemIDs(t, body)) != 2 {
		t.Errorf("second page: %d %s", status, body)
	}

	for _, bad := range []struct{ query, code string }{
		{"priority=P9", "invalid_filter"}, {"milestone=soon", "invalid_filter"}, {"cursor=%21%21", "invalid_cursor"}, {"limit=0", "invalid_filter"},
	} {
		status, body, _ := r.do(t, "GET", "/items?"+bad.query, nil)
		problemOf(t, status, body, 400, bad.code)
	}
}

func TestThePriorityAndTheMilestoneOfAnItemChange(t *testing.T) {
	r := boardDataRig(t)

	status, body, _ := r.do(t, "PATCH", "/items/s1", map[string]any{"priority": "P0", "milestone": 1})
	if status != 200 {
		t.Fatalf("%d %s", status, body)
	}
	item := objectOf(t, body)
	milestone, _ := item["milestone"].(map[string]any)
	if item["priority"] != "P0" || milestone["id"] != float64(1) || milestone["title"] != "Launch" || milestone["state"] != "open" || milestone["late"] != true {
		t.Errorf("item %s", body)
	}

	status, body, _ = r.do(t, "PATCH", "/items/s1", map[string]any{"milestone": 9})
	problemOf(t, status, body, 422, "milestone_unknown")
	status, body, _ = r.do(t, "PATCH", "/items/s1", map[string]any{"priority": "P9"})
	problemOf(t, status, body, 400, "invalid_item")
	status, body, _ = r.do(t, "PATCH", "/items/s1", map[string]any{})
	problemOf(t, status, body, 400, "invalid_request")

	status, body, _ = r.do(t, "PATCH", "/items/s1", map[string]any{"milestone": 0})
	if _, ok := objectOf(t, body)["milestone"]; status != 200 || ok {
		t.Errorf("detach: %d %s", status, body)
	}

	status, body, _ = r.do(t, "POST", "/items", map[string]any{"type": "Task", "title": "New", "priority": "P2", "project": "acme/site", "milestone": 2})
	if m, _ := objectOf(t, body)["milestone"].(map[string]any); status != 201 || m["title"] != "Later" || m["dueOn"] != nil {
		t.Errorf("creation with a milestone: %d %s", status, body)
	}
}

func TestTheMilestonesOfARepositoryAreListed(t *testing.T) {
	r := boardDataRig(t)
	status, body, _ := r.do(t, "GET", "/repositories/acme/site/milestones", nil)
	if status != 200 {
		t.Fatalf("%d %s", status, body)
	}
	var list struct {
		Milestones []map[string]any `json:"milestones"`
		State      string           `json:"state"`
	}
	_ = json.Unmarshal(body, &list)
	if list.State != "fresh" || len(list.Milestones) != 2 || list.Milestones[0]["title"] != "Launch" || list.Milestones[1]["dueOn"] != nil {
		t.Errorf("milestones %s", body)
	}
	status, body, _ = r.do(t, "GET", "/repositories/acme/unknown/milestones", nil)
	problemOf(t, status, body, 404, "repository_not_found")
}

func TestTheBoardGivesEveryColumnWithItsTotalAndItsFirstCards(t *testing.T) {
	r := boardDataRig(t)
	status, body, _ := r.do(t, "GET", "/board?client=acme&perColumn=1", nil)
	if status != 200 {
		t.Fatalf("%d %s", status, body)
	}
	var board struct {
		Columns []struct {
			ID    string `json:"id"`
			Total int    `json:"total"`
			Cards []struct {
				Item    map[string]any `json:"item"`
				LastRun any            `json:"lastRun"`
			} `json:"cards"`
		} `json:"columns"`
		Clients []struct {
			Client string `json:"client"`
			Cards  int    `json:"cards"`
		} `json:"clients"`
	}
	if err := json.Unmarshal(body, &board); err != nil {
		t.Fatal(err)
	}
	if len(board.Columns) != 7 || board.Columns[0].ID != "idea" || board.Columns[0].Total != 2 || len(board.Columns[0].Cards) != 1 {
		t.Fatalf("board %s", body)
	}
	if c := board.Columns[0].Cards[0]; c.Item["id"] != "s1" || c.LastRun != nil {
		t.Errorf("first idea %+v", c)
	}
	if len(board.Clients) != 3 || board.Clients[0].Client != "acme" || board.Clients[0].Cards != 2 {
		t.Errorf("clients %+v", board.Clients)
	}
	status, body, _ = r.do(t, "GET", "/board?priority=P8", nil)
	problemOf(t, status, body, 400, "invalid_filter")
}

func TestTheClientsAreListedAndMarkedAsFavorites(t *testing.T) {
	r := boardDataRig(t)
	if status, body, _ := r.do(t, "PUT", "/clients/gregory/favorite", nil); status != 204 {
		t.Fatalf("favorite: %d %s", status, body)
	}
	status, body, _ := r.do(t, "GET", "/clients?show=all", nil)
	if status != 200 {
		t.Fatalf("%d %s", status, body)
	}
	var list struct {
		Clients []map[string]any `json:"clients"`
		Total   int              `json:"total"`
		Limit   int              `json:"limit"`
	}
	_ = json.Unmarshal(body, &list)
	if list.Total != 3 || list.Limit != 10 {
		t.Fatalf("clients %s", body)
	}
	acme := list.Clients[0]
	next, _ := acme["nextMilestone"].(map[string]any)
	if acme["name"] != "acme" || acme["kind"] != "organization" || acme["openCards"] != float64(2) || acme["awaitingYou"] != float64(0) ||
		next["title"] != "Launch" || next["late"] != true || acme["favorite"] != false {
		t.Errorf("acme %v", acme)
	}
	if other := list.Clients[2]; other["name"] != "other" || other["kind"] != nil || other["lastActivity"] != nil {
		t.Errorf("other %v", other)
	}

	_, body, _ = r.do(t, "GET", "/clients?show=favorites", nil)
	_ = json.Unmarshal(body, &list)
	if list.Total != 1 || list.Clients[0]["name"] != "gregory" {
		t.Errorf("favorites %s", body)
	}
	if status, _, _ := r.do(t, "DELETE", "/clients/gregory/favorite", nil); status != 204 {
		t.Errorf("removal: %d", status)
	}
	status, body, _ = r.do(t, "GET", "/clients?show=soon", nil)
	problemOf(t, status, body, 400, "invalid_filter")
}

func TestACrossSiteBrowserCannotChangeTheFavorites(t *testing.T) {
	r := boardDataRig(t)
	for _, method := range []string{"PUT", "DELETE"} {
		status, body := r.onHost(t, workstation, method, "/clients/acme/favorite", nil, "Sec-Fetch-Site", "cross-site")
		problemOf(t, status, body, 403, "cross_site_request")
	}
	if status, _ := r.onHost(t, workstation, "PUT", "/clients/acme/favorite", nil, "Sec-Fetch-Site", "same-origin", "Origin", "http://"+workstation); status != 204 {
		t.Errorf("same-site favorite: %d, want 204", status)
	}
}

// failedRuns is a RunStatuses that lists every run failed at the step apply.
type failedRuns struct{}

func (failedRuns) Run(context.Context, domain.RunID) (application.RunFact, bool, error) {
	return application.RunFact{Status: "failed", FailedStep: "apply", FailedOutput: "Error: the change has no tasks\n    at main (run.js:1:1)\n"}, true, nil
}

func TestTheBoardGivesTheCauseOfTheFailedLastRunOfACard(t *testing.T) {
	r := boardDataRig(t)
	r.svc.Links, r.svc.RunFacts = r.store.Links(), failedRuns{}
	if err := r.store.Links().Link(context.Background(), "run-7", "s1", "run-7", ""); err != nil {
		t.Fatal(err)
	}
	status, body, _ := r.do(t, "GET", "/board?client=acme", nil)
	if status != 200 {
		t.Fatalf("%d %s", status, body)
	}
	var board struct {
		Columns []struct {
			Cards []struct {
				Item    struct{ ID string } `json:"item"`
				LastRun *struct {
					Status string         `json:"status"`
					Cause  map[string]any `json:"cause"`
				} `json:"lastRun"`
			} `json:"cards"`
		} `json:"columns"`
	}
	if err := json.Unmarshal(body, &board); err != nil {
		t.Fatal(err)
	}
	for _, c := range board.Columns {
		for _, card := range c.Cards {
			if card.Item.ID != "s1" {
				continue
			}
			want := map[string]any{"step": "apply", "reason": nil, "summary": "Error: the change has no tasks"}
			if card.LastRun == nil || card.LastRun.Status != "failed" || !maps.Equal(card.LastRun.Cause, want) {
				t.Errorf("last run %+v, want failed with the cause %v", card.LastRun, want)
			}
			return
		}
	}
	t.Fatalf("no card s1 in %s", body)
}

// runningRuns is a RunStatuses that lists every run running at a step, with or without its total of steps.
type runningRuns struct{ total int }

func (r runningRuns) Run(context.Context, domain.RunID) (application.RunFact, bool, error) {
	return application.RunFact{
		Status: "running", StartedAt: time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC), Workflow: "openspec-tdd/flow-apply",
		CurrentStep: "test", StepsDone: 2, StepsTotal: r.total,
	}, true, nil
}

func TestTheBoardGivesTheProgressOfTheActiveLastRunOfACard(t *testing.T) {
	for _, c := range []struct {
		total int
		want  any
	}{{6, float64(6)}, {0, nil}} {
		r := boardDataRig(t)
		r.svc.Links, r.svc.RunFacts = r.store.Links(), runningRuns{total: c.total}
		if err := r.store.Links().Link(context.Background(), "run-8", "s1", "run-8", ""); err != nil {
			t.Fatal(err)
		}
		status, body, _ := r.do(t, "GET", "/board?client=acme", nil)
		if status != 200 {
			t.Fatalf("%d %s", status, body)
		}
		var board struct {
			Columns []struct {
				Cards []struct {
					Item    struct{ ID string } `json:"item"`
					LastRun map[string]any      `json:"lastRun"`
				} `json:"cards"`
			} `json:"columns"`
		}
		if err := json.Unmarshal(body, &board); err != nil {
			t.Fatal(err)
		}
		var run map[string]any
		for _, col := range board.Columns {
			for _, card := range col.Cards {
				if card.Item.ID == "s1" {
					run = card.LastRun
				}
			}
		}
		want := map[string]any{
			"id": "run-8", "status": "running", "workflow": "openspec-tdd/flow-apply", "currentStep": "test",
			"stepsDone": float64(2), "startedAt": "2026-12-01T09:00:00Z",
		}
		if c.want != nil {
			want["stepsTotal"] = c.want
		}
		if !maps.Equal(run, want) {
			t.Errorf("total %d: last run %v, want %v", c.total, run, want)
		}
	}
}
