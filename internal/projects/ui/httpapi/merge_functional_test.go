package httpapi_test

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gplanchat/susan/internal/projects/application"
	"github.com/gplanchat/susan/internal/projects/domain"
	"github.com/gplanchat/susan/internal/projects/ui/httpapi"
)

// evidenceFacts is a FactSource that gives the same evidence for every item.
type evidenceFacts struct{ evidence domain.Evidence }

func (f evidenceFacts) Facts(context.Context, *domain.Item) (domain.Evidence, error) {
	return f.evidence, nil
}

// heads is a fake BranchHeadReader: it gives the head of the branches it lists, or fails with err when err is set.
type heads struct {
	shas map[string]string
	err  error
}

func (h *heads) Head(_ context.Context, _, branch string) (string, bool, error) {
	if h.err != nil {
		return "", false, h.err
	}
	sha, found := h.shas[branch]
	return sha, found, nil
}

// gate is a fake GateReader whose heads are those of heads, whose default branch main is at ba5e001, and whose branches
// change the tooling paths of tooling (none when it is nil).
type gate struct {
	*heads
	tooling []string
}

func (gate) DefaultHead(context.Context, string) (string, string, error) {
	return "main", "ba5e001", nil
}

func (g *gate) Tooling(context.Context, string, string, string) ([]string, error) {
	return g.tooling, nil
}

type mergeRig struct {
	*rig
	op      *operator
	heads   *heads
	gate    *gate
	handler http.Handler
	item    string
}

// newMergeRig serves the handler of newRig with a recording operator, the fake heads of docs/propose-export-csv and
// change/export-csv, the given evidence and progress, and a server whose LocalWrites is local. It creates item-1, of
// susan/export-csv, which newRig links to the work runs run-1 then run-2.
func newMergeRig(t *testing.T, evidence domain.Evidence, progress application.ChangeProgress, local func(*http.Request) bool) *mergeRig {
	t.Helper()
	r := newRig(t)
	op := &operator{}
	h := &heads{shas: map[string]string{"docs/propose-export-csv": "d0c5000", "change/export-csv": "c0ffee1"}}
	links := r.store.Links()
	r.svc.Runs, r.svc.Links, r.svc.MergeRecords, r.svc.BranchHeads = op, links, links, h
	g := &gate{heads: h}
	r.svc.GateEvents, r.svc.GateReader = links, g
	r.svc.Facts = evidenceFacts{evidence}
	r.svc.Progress = &progressReader{progress: progress}
	server := httpapi.NewServer(r.svc, tokens{}, r.relay, slog.New(slog.NewTextHandler(r.logs, nil)))
	server.LocalWrites = local
	handler := server.Handler()
	r.srv = httptest.NewServer(handler)
	t.Cleanup(r.srv.Close)
	v, err := r.svc.CreateItem(context.Background(), application.NewItem{Type: domain.Task, Title: "Export CSV", Priority: domain.P1, Project: "susan", Change: "export-csv"},
		domain.Creator{Kind: domain.Human, Name: "dashboard"})
	if err != nil {
		t.Fatal(err)
	}
	return &mergeRig{rig: r, op: op, heads: h, gate: g, handler: handler, item: string(v.Item.ID())}
}

func (r *mergeRig) wantNoStart(t *testing.T) {
	t.Helper()
	if n := r.op.startedSpecs(); n != 0 {
		t.Errorf("the starter received %d runs, want none: %+v", n, r.op.specs)
	}
}

func mergeProgress(done, total int, accepted, archived application.Place) application.ChangeProgress {
	return application.ChangeProgress{
		Known: true, DraftingBranch: true, Accepted: accepted, Archived: archived,
		Tasks: &application.TaskCount{Done: done, Total: total}, ChangeBranch: "change/export-csv",
	}
}

// Spec dashboard-api « Merge route of an item », « Guards of the merge route », « Last merge of an item ».
func TestMergeRoute(t *testing.T) {
	none, branch := application.PlaceNone, application.PlaceBranch
	backlogAccepted := mergeProgress(0, 12, branch, none)

	t.Run("Acceptance to merge: 201 with the run, and merge-change starts on docs/propose-export-csv at its head", func(t *testing.T) {
		r := newMergeRig(t, domain.Evidence{}, backlogAccepted, nil)

		status, body := r.onHost(t, workstation, "POST", "/items/"+r.item+"/merge", nil)

		if status != 201 {
			t.Fatalf("POST /items/%s/merge: %d %s, want 201", r.item, status, body)
		}
		if !strings.Contains(string(body), "wr-1") {
			t.Errorf("the body does not carry the run wr-1: %s", body)
		}
		if len(r.op.specs) != 1 {
			t.Fatalf("the starter received %+v, want one run", r.op.specs)
		}
		spec := r.op.specs[0]
		if spec.Project != "susan" || spec.Workflow != "merge-change" || spec.Inputs["branch"] != "docs/propose-export-csv" || spec.Inputs["expected_head"] != "d0c5000" {
			t.Errorf("the starter received %+v, want merge-change of susan on docs/propose-export-csv at d0c5000", spec)
		}
		linked, err := r.store.Links().LinksOf(context.Background(), domain.ItemID(r.item))
		if err != nil || len(linked) == 0 || linked[len(linked)-1] != (application.RunLink{Run: "wr-1", Kind: domain.MergeRun}) {
			t.Errorf("links of %s: %+v (error %v), want wr-1 last with kind merge", r.item, linked, err)
		}
	})

	t.Run("Change in review with open tasks: 409 nothing_to_merge and no start", func(t *testing.T) {
		r := newMergeRig(t, domain.Evidence{Started: true, PROpen: true}, mergeProgress(11, 12, branch, none), nil)

		status, body := r.onHost(t, workstation, "POST", "/items/"+r.item+"/merge", nil)

		problemOf(t, status, body, 409, "nothing_to_merge")
		r.wantNoStart(t)
	})

	t.Run("Nothing to merge: a branch the forge does not list gives 409 nothing_to_merge and no start", func(t *testing.T) {
		r := newMergeRig(t, domain.Evidence{}, backlogAccepted, nil)
		r.heads.shas = map[string]string{}

		status, body := r.onHost(t, workstation, "POST", "/items/"+r.item+"/merge", nil)

		problemOf(t, status, body, 409, "nothing_to_merge")
		r.wantNoStart(t)
	})

	t.Run("Merge while a run is active: 409 run_active and no start", func(t *testing.T) {
		r := newMergeRig(t, domain.Evidence{}, backlogAccepted, nil)
		r.svc.Activity = &activity{active: true}

		status, body := r.onHost(t, workstation, "POST", "/items/"+r.item+"/merge", nil)

		problemOf(t, status, body, 409, "run_active")
		r.wantNoStart(t)
	})

	t.Run("Forge unreadable: 502 forge_unavailable and no start", func(t *testing.T) {
		r := newMergeRig(t, domain.Evidence{}, backlogAccepted, nil)
		r.heads.err = io.ErrUnexpectedEOF

		status, body := r.onHost(t, workstation, "POST", "/items/"+r.item+"/merge", nil)

		problemOf(t, status, body, 502, "forge_unavailable")
		if strings.Contains(string(body), "unexpected EOF") {
			t.Errorf("the internal cause is in the answer: %s", body)
		}
		r.wantNoStart(t)
	})

	t.Run("Cross-site merge: 403 cross_site_request and no start", func(t *testing.T) {
		r := newMergeRig(t, domain.Evidence{}, backlogAccepted, nil)

		status, body := r.onHost(t, workstation, "POST", "/items/"+r.item+"/merge", nil, "Sec-Fetch-Site", "cross-site")

		problemOf(t, status, body, 403, "cross_site_request")
		r.wantNoStart(t)
	})

	t.Run("Merge through the ingress without the sign-in: 403 sign_in_required and no start", func(t *testing.T) {
		r := newMergeRig(t, domain.Evidence{}, backlogAccepted, onWorkstation)

		status, body := r.onHost(t, ingress, "POST", "/items/"+r.item+"/merge", nil)

		problemOf(t, status, body, 403, "sign_in_required")
		r.wantNoStart(t)
	})

	t.Run("Merge stopped on a conflict: GET /items/{id} returns lastMerge with the run, the branch and conflict", func(t *testing.T) {
		r := newMergeRig(t, domain.Evidence{Started: true, PROpen: true}, mergeProgress(12, 12, branch, none), nil)
		ctx, links := context.Background(), r.store.Links()
		if err := links.Link(ctx, "r0", domain.ItemID(r.item), "r0", domain.MergeRun); err != nil {
			t.Fatal(err)
		}
		if err := links.BeginMerge(ctx, "r0", "change/export-csv", "0ld0001", "", "", 0, domain.GateEvent{}); err != nil {
			t.Fatal(err)
		}
		if _, err := links.RecordMerge(ctx, "r0", application.MergeRecord{Outcome: domain.MergeConflict}, domain.GateEvent{}); err != nil {
			t.Fatal(err)
		}

		status, body, _ := r.do(t, "GET", "/items/"+r.item, nil)

		if status != 200 {
			t.Fatalf("GET /items/%s: %d %s, want 200", r.item, status, body)
		}
		last, _ := objectOf(t, body)["lastMerge"].(map[string]any)
		if last["run"] != "r0" || last["branch"] != "change/export-csv" || last["outcome"] != "conflict" {
			t.Errorf("lastMerge = %v, want the run r0, the branch change/export-csv and conflict: %s", last, body)
		}
		assertMatches(t, "/components/schemas/Item", body)
	})
}

// fromAddress sends the request on host from the remote address addr, without the headers of a browser.
func (r *mergeRig) fromAddress(host, addr, method, path string) (int, []byte) {
	req := httptest.NewRequest(method, path, nil)
	req.Host, req.RemoteAddr = host, addr
	rec := httptest.NewRecorder()
	r.handler.ServeHTTP(rec, req)
	return rec.Code, rec.Body.Bytes()
}

// gateEvents gives the gate events of susan/export-csv.
func (r *mergeRig) gateEvents(t *testing.T) []domain.GateEvent {
	t.Helper()
	events, err := r.store.Links().Stream(context.Background(), domain.GateStream("susan", "export-csv"))
	if err != nil {
		t.Fatal(err)
	}
	return events
}

// gated makes susan a gated project whose only acceptor is alice, on a dashboard behind the sign-in.
func (r *mergeRig) gated() {
	r.svc.Gated = func(project string) bool { return project == "susan" }
	r.svc.Settings.Acceptors, r.svc.Settings.SSO = []string{"alice"}, true
}

// Spec branch-merge « No verification of a branch that changes its tooling paths »; dashboard-api « Acceptor of the
// merge of a gated project », « Merge route of an item ».
func TestMergeRouteGate(t *testing.T) {
	backlogAccepted := mergeProgress(0, 12, application.PlaceBranch, application.PlaceNone)
	const user = "X-Auth-Request-Preferred-Username"

	t.Run("Branch adds a workflow: 409 tooling_changed naming the path, and no start", func(t *testing.T) {
		r := newMergeRig(t, domain.Evidence{}, backlogAccepted, nil)
		r.gate.tooling = []string{".awf/workflows/merge-change.yaml"}

		status, body := r.onHost(t, workstation, "POST", "/items/"+r.item+"/merge", nil)

		p := problemOf(t, status, body, 409, "tooling_changed")
		if paths, _ := p["paths"].([]any); len(paths) != 1 || paths[0] != ".awf/workflows/merge-change.yaml" {
			t.Errorf("paths = %v, want [.awf/workflows/merge-change.yaml]: %s", p["paths"], body)
		}
		r.wantNoStart(t)
	})

	t.Run("Merge posted by a non-acceptor: bob behind the sign-in gets 403 not_an_acceptor, no run and no event", func(t *testing.T) {
		r := newMergeRig(t, domain.Evidence{}, backlogAccepted, nil)
		r.gated()

		status, body := r.onHost(t, ingress, "POST", "/items/"+r.item+"/merge", nil, user, "bob")

		problemOf(t, status, body, 403, "not_an_acceptor")
		r.wantNoStart(t)
		if events := r.gateEvents(t); len(events) != 0 {
			t.Errorf("gate events = %+v, want none", events)
		}
	})

	t.Run("Local author behind the sign-in: a loopback request without the header gets 403 not_an_acceptor and no run", func(t *testing.T) {
		r := newMergeRig(t, domain.Evidence{}, backlogAccepted, nil)
		r.gated()

		status, body := r.fromAddress(workstation, "127.0.0.1:41000", "POST", "/items/"+r.item+"/merge")

		problemOf(t, status, body, 403, "not_an_acceptor")
		r.wantNoStart(t)
	})

	t.Run("Request without an author: another address without the header gets 403 sign_in_required and no run", func(t *testing.T) {
		r := newMergeRig(t, domain.Evidence{}, backlogAccepted, nil)
		r.gated()

		status, body := r.fromAddress(workstation, "10.1.2.3:41000", "POST", "/items/"+r.item+"/merge")

		problemOf(t, status, body, 403, "sign_in_required")
		r.wantNoStart(t)
	})

	t.Run("Merge posted by an acceptor: verification_requested carries the author of the sign-in header", func(t *testing.T) {
		r := newMergeRig(t, domain.Evidence{}, backlogAccepted, nil)
		r.gated()

		status, body := r.onHost(t, ingress, "POST", "/items/"+r.item+"/merge", nil, user, "alice")

		if status != 201 {
			t.Fatalf("POST /items/%s/merge: %d %s, want 201", r.item, status, body)
		}
		events := r.gateEvents(t)
		if len(events) != 1 || events[0].Type != domain.VerificationRequested || events[0].Author != "alice" {
			t.Errorf("gate events = %+v, want one verification_requested by alice", events)
		}
	})
}
