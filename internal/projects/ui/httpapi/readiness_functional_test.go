package httpapi_test

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gplanchat/susan/internal/projects/ui/httpapi"
	"github.com/gplanchat/susan/internal/repoprep"
)

// refusal is an error that carries a refusal for the person, as the wiring and the operator client give them.
type refusal struct{ code string }

func (r *refusal) Error() string { return "refused" }
func (r *refusal) Refusal() (code, title, hint string) {
	return r.code, "Titre « " + r.code + " »", "Que faire."
}

type fakePreparer struct {
	result repoprep.Result
	err    error
	files  []httpapi.PreparedFile
	author *httpapi.Author
	calls  int
}

func (f *fakePreparer) Readiness(_ context.Context, repository string) (string, repoprep.Result, error) {
	return "trunk", f.result, f.err
}

func (f *fakePreparer) Prepare(_ context.Context, repository string, files []httpapi.PreparedFile, author *httpapi.Author) (httpapi.Preparation, error) {
	f.calls++
	f.files, f.author = files, author
	if f.err != nil {
		return httpapi.Preparation{}, f.err
	}
	return httpapi.Preparation{Branch: "trunk", Commit: "c0ffee", Files: files}, nil
}

func preparationServer(t *testing.T, prep *fakePreparer, configure func(*httpapi.Server)) *httptest.Server {
	t.Helper()
	r := newRig(t)
	server := httpapi.NewServer(r.svc, tokens{}, r.relay, slog.New(slog.DiscardHandler))
	server.Preparer = prep
	if configure != nil {
		configure(server)
	}
	srv := httptest.NewServer(server.Handler())
	t.Cleanup(srv.Close)
	return srv
}

func TestReadinessListsTheChecksAndTheProposal(t *testing.T) {
	plan, err := repoprep.Plan(emptyRepository{}, "localhost:32000/nexus/nexus-runner-flow:new")
	if err != nil {
		t.Fatal(err)
	}
	srv := preparationServer(t, &fakePreparer{result: plan}, nil)
	res, err := http.Get(srv.URL + "/repositories/acme/shop/readiness")
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	var body struct {
		Repository, Branch string
		Ready              bool
		Checks             []struct {
			ID     string `json:"id"`
			OK     bool   `json:"ok"`
			Detail string
			Manual bool
		}
		Proposal []struct{ Path, Action, Summary string }
	}
	if res.StatusCode != http.StatusOK || json.NewDecoder(res.Body).Decode(&body) != nil {
		t.Fatalf("status %d", res.StatusCode)
	}
	if body.Repository != "acme/shop" || body.Branch != "trunk" || body.Ready || len(body.Checks) != 5 || len(body.Proposal) != len(plan.Changes) {
		t.Fatalf("got %+v", body)
	}
	for _, c := range body.Checks {
		if c.OK || c.Detail == "" || c.Manual {
			t.Fatalf("check %+v", c)
		}
	}
	for _, p := range body.Proposal {
		if p.Action != "create" || p.Summary == "" {
			t.Fatalf("file %+v", p)
		}
	}
}

func TestReadinessProblemsCarryTheRefusal(t *testing.T) {
	for code, status := range map[string]int{
		"repository_unreadable": http.StatusNotFound, "forge_unreachable": http.StatusBadGateway,
		"readiness_unavailable": http.StatusServiceUnavailable,
	} {
		srv := preparationServer(t, &fakePreparer{err: &refusal{code}}, nil)
		res, err := http.Get(srv.URL + "/repositories/acme/shop/readiness")
		if err != nil {
			t.Fatal(err)
		}
		var p struct {
			Code    string
			Refusal struct{ Code, Title string }
		}
		_ = json.NewDecoder(res.Body).Decode(&p)
		res.Body.Close()
		if res.StatusCode != status || p.Refusal.Code != code || p.Refusal.Title == "" {
			t.Errorf("%s: got %d %+v", code, res.StatusCode, p)
		}
	}
}

func postFiles(t *testing.T, srv *httptest.Server, body string, header map[string]string) *http.Response {
	t.Helper()
	req, _ := http.NewRequest(http.MethodPost, srv.URL+"/repositories/acme/shop/preparation", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	for k, v := range header {
		req.Header.Set(k, v)
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { res.Body.Close() })
	return res
}

func TestPreparationIsCommittedWithTheSignedInAuthor(t *testing.T) {
	prep := &fakePreparer{}
	srv := preparationServer(t, prep, func(s *httpapi.Server) {
		s.Author = func(r *http.Request) *httpapi.Author {
			return &httpapi.Author{Name: r.Header.Get("X-Auth-Request-User"), Email: "ada@example.org"}
		}
	})
	res := postFiles(t, srv, `{"files":[{"path":".gitignore","action":"update"}]}`, map[string]string{"X-Auth-Request-User": "ada"})
	var out struct {
		Committed bool
		Commit    string
	}
	_ = json.NewDecoder(res.Body).Decode(&out)
	if res.StatusCode != http.StatusCreated || !out.Committed || out.Commit != "c0ffee" {
		t.Fatalf("got %d %+v", res.StatusCode, out)
	}
	if len(prep.files) != 1 || prep.files[0].Path != ".gitignore" || prep.author == nil || prep.author.Name != "ada" {
		t.Fatalf("asked %+v %+v", prep.files, prep.author)
	}
}

func TestPreparationRefusals(t *testing.T) {
	for code, status := range map[string]int{"preparation_outdated": http.StatusConflict, "repository_setup_disabled": http.StatusBadGateway} {
		srv := preparationServer(t, &fakePreparer{err: &refusal{code}}, nil)
		res := postFiles(t, srv, `{"files":[]}`, nil)
		var p struct{ Refusal struct{ Code string } }
		_ = json.NewDecoder(res.Body).Decode(&p)
		if res.StatusCode != status || p.Refusal.Code != code {
			t.Errorf("%s: got %d %+v", code, res.StatusCode, p)
		}
	}
	prep := &fakePreparer{}
	srv := preparationServer(t, prep, nil)
	if res := postFiles(t, srv, `{"files":[{"path":"a","action":"delete"}]}`, nil); res.StatusCode != http.StatusBadRequest {
		t.Errorf("unknown action: %d", res.StatusCode)
	}
	if prep.calls != 0 {
		t.Fatalf("the operator was called %d times", prep.calls)
	}
}

func TestPreparationNeedsTheSignInAndTheSameSite(t *testing.T) {
	prep := &fakePreparer{}
	srv := preparationServer(t, prep, func(s *httpapi.Server) { s.LocalWrites = func(*http.Request) bool { return false } })
	if res := postFiles(t, srv, `{"files":[]}`, nil); res.StatusCode != http.StatusForbidden {
		t.Errorf("without sign-in: %d", res.StatusCode)
	}
	open := preparationServer(t, prep, nil)
	if res := postFiles(t, open, `{"files":[]}`, map[string]string{"Sec-Fetch-Site": "cross-site"}); res.StatusCode != http.StatusForbidden {
		t.Errorf("cross-site: %d", res.StatusCode)
	}
	if prep.calls != 0 {
		t.Fatalf("the operator was called %d times", prep.calls)
	}
}

type emptyRepository struct{}

func (emptyRepository) File(string) ([]byte, bool, error) { return nil, false, nil }
func (emptyRepository) Dir(string) (bool, error)          { return false, nil }
