package httpapi_test

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gplanchat/susan/internal/projects/application"
	"github.com/gplanchat/susan/internal/projects/ui/httpapi"
)

type fakeOpener struct {
	got []httpapi.PullRequestOrder
	out httpapi.OpenedPullRequest
	err error
}

func (f *fakeOpener) OpenPullRequest(_ context.Context, order httpapi.PullRequestOrder) (httpapi.OpenedPullRequest, error) {
	f.got = append(f.got, order)
	return f.out, f.err
}

// pullRequestServer serves an item of acme/shop, change add-auth, whose progress found the build branch feat/add-auth.
func pullRequestServer(t *testing.T, opener *fakeOpener, progress application.ChangeProgress, configure func(*httpapi.Server)) (*httptest.Server, string) {
	t.Helper()
	r := newRig(t)
	r.svc.Progress = &progressReader{progress: progress}
	r.svc.Branches = branches{application.BuildBranch{Name: "feat/add-auth", DefaultBranch: "trunk", Ahead: 2}, true}
	r.svc.Settings.BaseURL = "https://board.example"
	id := createItem(t, r, "acme/shop")
	server := httpapi.NewServer(r.svc, tokens{}, r.relay, slog.New(slog.DiscardHandler))
	if opener != nil {
		server.PullRequests = opener
	}
	if configure != nil {
		configure(server)
	}
	srv := httptest.NewServer(server.Handler())
	t.Cleanup(srv.Close)
	return srv, id
}

var builtProgress = application.ChangeProgress{Known: true, Accepted: application.PlaceMain, Archived: application.PlaceNone,
	Tasks: &application.TaskCount{Done: 3, Total: 3}, ChangeBranch: "feat/add-auth"}

func postPullRequest(t *testing.T, srv *httptest.Server, id string) (*http.Response, map[string]any) {
	t.Helper()
	res, err := http.Post(srv.URL+"/items/"+id+"/pull-request", "application/json", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	var body map[string]any
	_ = json.NewDecoder(res.Body).Decode(&body)
	return res, body
}

func TestOpeningThePullRequestOfAnItem(t *testing.T) {
	t.Run("asks the operator for the build branch into the default branch, and answers its pull request", func(t *testing.T) {
		opener := &fakeOpener{out: httpapi.OpenedPullRequest{Number: 7, Url: "https://forge.example/acme/shop/pulls/7", Created: true}}
		srv, id := pullRequestServer(t, opener, builtProgress, nil)
		res, body := postPullRequest(t, srv, id)
		if res.StatusCode != http.StatusCreated || body["number"] != float64(7) || body["created"] != true {
			t.Fatalf("got %d %v", res.StatusCode, body)
		}
		want := httpapi.PullRequestOrder{Repository: "acme/shop", Head: "feat/add-auth", Base: "trunk", Change: "add-auth", Item: id, Link: "https://board.example/board"}
		if len(opener.got) != 1 || opener.got[0] != want {
			t.Fatalf("order = %+v, want %+v", opener.got, want)
		}
	})

	t.Run("a pull request already open is 200", func(t *testing.T) {
		srv, id := pullRequestServer(t, &fakeOpener{out: httpapi.OpenedPullRequest{Number: 4, Url: "u"}}, builtProgress, nil)
		if res, _ := postPullRequest(t, srv, id); res.StatusCode != http.StatusOK {
			t.Fatalf("got %d", res.StatusCode)
		}
	})

	t.Run("an item whose progress found no build branch is not ready, the operator is not asked", func(t *testing.T) {
		opener := &fakeOpener{}
		noBranch := builtProgress
		noBranch.ChangeBranch = ""
		srv, id := pullRequestServer(t, opener, noBranch, nil)
		res, body := postPullRequest(t, srv, id)
		refusal, _ := body["refusal"].(map[string]any)
		if res.StatusCode != http.StatusConflict || body["code"] != "pull_request_not_ready" || refusal["title"] == nil || len(opener.got) != 0 {
			t.Fatalf("got %d %v", res.StatusCode, body)
		}
	})

	t.Run("a refusal of the operator is 502 with its refusal", func(t *testing.T) {
		srv, id := pullRequestServer(t, &fakeOpener{err: &refusal{code: "nothing_to_merge"}}, builtProgress, nil)
		res, body := postPullRequest(t, srv, id)
		refusal, _ := body["refusal"].(map[string]any)
		if res.StatusCode != http.StatusBadGateway || body["code"] != "pull_request_refused" || refusal["code"] != "nothing_to_merge" {
			t.Fatalf("got %d %v", res.StatusCode, body)
		}
	})

	t.Run("without operator, 503", func(t *testing.T) {
		srv, id := pullRequestServer(t, nil, builtProgress, nil)
		res, body := postPullRequest(t, srv, id)
		if res.StatusCode != http.StatusServiceUnavailable || body["code"] != "pull_requests_unavailable" {
			t.Fatalf("got %d %v", res.StatusCode, body)
		}
	})

	t.Run("off localhost without sign-in, nothing is asked", func(t *testing.T) {
		opener := &fakeOpener{}
		srv, id := pullRequestServer(t, opener, builtProgress, func(s *httpapi.Server) { s.LocalWrites = func(*http.Request) bool { return false } })
		res, body := postPullRequest(t, srv, id)
		if res.StatusCode != http.StatusForbidden || body["code"] != "sign_in_required" || len(opener.got) != 0 {
			t.Fatalf("got %d %v", res.StatusCode, body)
		}
	})

	t.Run("an unknown item is 404", func(t *testing.T) {
		srv, _ := pullRequestServer(t, &fakeOpener{}, builtProgress, nil)
		res, _ := postPullRequest(t, srv, "item-missing")
		if res.StatusCode != http.StatusNotFound {
			t.Fatalf("got %d", res.StatusCode)
		}
	})
}
