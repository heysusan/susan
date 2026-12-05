package httpapi_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gplanchat/susan/internal/servers/application"
	"github.com/gplanchat/susan/internal/servers/domain"
	"github.com/gplanchat/susan/internal/servers/infrastructure/memory"
	"github.com/gplanchat/susan/internal/servers/ui/httpapi"
)

var t0 = time.Date(2026, 10, 27, 9, 0, 0, 0, time.UTC)

type prober map[string]application.Probe

func (p prober) Probe(_ context.Context, a domain.Address) application.Probe { return p[a.String()] }

// brokenRegistry fails like a disk that cannot be read.
type brokenRegistry struct{ *memory.Registry }

func (brokenRegistry) List(context.Context) ([]domain.Server, error) {
	return nil, errors.New("/secret/path/servers.json: permission denied")
}

type fixture struct {
	handler http.Handler
	logs    *strings.Builder
}

func setup(t *testing.T, registry application.Registry, probes prober) fixture {
	t.Helper()
	logs := &strings.Builder{}
	var n atomic.Int32
	now := func() time.Time { return t0 }
	newID := func() domain.ServerID { return domain.ServerID("id" + string(rune('0'+n.Add(1)))) }
	server := httpapi.NewServer(
		application.NewListServers(registry, probes, now),
		application.NewRegisterServer(registry, newID, now),
		application.NewRemoveServer(registry),
		slog.New(slog.NewTextHandler(logs, nil)),
	)
	return fixture{handler: server.Handler(), logs: logs}
}

func do(t *testing.T, h http.Handler, method, target, body string) (int, string, []byte) {
	t.Helper()
	req := httptest.NewRequest(method, target, strings.NewReader(body))
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	raw, _ := io.ReadAll(rec.Body)
	return rec.Code, rec.Header().Get("Content-Type"), raw
}

type problemBody struct {
	Code   string `json:"code"`
	Status int    `json:"status"`
	Detail string `json:"detail"`
}

func TestRegisterThenListGivesTheServersWithTheirReachabilityInTheContractShape(t *testing.T) {
	f := setup(t, memory.NewRegistry(), prober{
		"http://a:2511": {Reachable: true},
		"http://b:2511": {Reason: application.ReasonTimeout},
	})
	code, ctype, body := do(t, f.handler, http.MethodPost, "/servers", `{"name":" park ","url":"http://A:2511/"}`)
	if code != http.StatusCreated || !strings.HasPrefix(ctype, "application/json") {
		t.Fatalf("register: %d %s %s", code, ctype, body)
	}
	assertMatches(t, serverEntry, body)
	var created struct {
		ID           string                 `json:"id"`
		Name         string                 `json:"name"`
		URL          string                 `json:"url"`
		Reachability struct{ State string } `json:"reachability"`
	}
	_ = json.Unmarshal(body, &created)
	if created.Name != "park" || created.URL != "http://a:2511" || created.Reachability.State != "unknown" || created.ID == "" {
		t.Fatalf("created = %+v", created)
	}
	if code, _, body := do(t, f.handler, http.MethodPost, "/servers", `{"name":"shop","url":"http://b:2511"}`); code != http.StatusCreated {
		t.Fatalf("second register: %d %s", code, body)
	}

	code, _, body = do(t, f.handler, http.MethodGet, "/servers", "")
	if code != http.StatusOK {
		t.Fatalf("list: %d %s", code, body)
	}
	assertMatches(t, serverList, body)
	var list struct {
		Items []struct {
			Name         string
			Reachability struct {
				State  string
				Reason *string
			}
		}
	}
	_ = json.Unmarshal(body, &list)
	if len(list.Items) != 2 || list.Items[0].Name != "park" || list.Items[0].Reachability.State != "reachable" || list.Items[0].Reachability.Reason != nil {
		t.Fatalf("list = %+v", list)
	}
	if got := list.Items[1].Reachability; got.State != "unreachable" || got.Reason == nil || *got.Reason != "timeout" {
		t.Fatalf("second = %+v", got)
	}
}

func TestAnEmptyListIsAnEmptyArrayAndNotNull(t *testing.T) {
	f := setup(t, memory.NewRegistry(), prober{})
	_, _, body := do(t, f.handler, http.MethodGet, "/servers", "")
	assertMatches(t, serverList, body)
	if !strings.Contains(string(body), `"items":[]`) {
		t.Fatalf("body = %s", body)
	}
}

func TestRegistrationRefusalsAreProblemsWithStableCodes(t *testing.T) {
	f := setup(t, memory.NewRegistry(), prober{})
	if code, _, _ := do(t, f.handler, http.MethodPost, "/servers", `{"name":"park","url":"http://a:2511"}`); code != http.StatusCreated {
		t.Fatal("setup")
	}
	cases := []struct {
		label, body string
		status      int
		code        string
	}{
		{"empty name", `{"name":"  ","url":"http://x"}`, 400, "invalid_server_name"},
		{"long name", `{"name":"` + strings.Repeat("a", 65) + `","url":"http://x"}`, 400, "invalid_server_name"},
		{"no scheme", `{"name":"x","url":"127.0.0.1:2511"}`, 400, "invalid_server_url"},
		{"ftp", `{"name":"x","url":"ftp://host"}`, 400, "invalid_server_url"},
		{"credentials", `{"name":"x","url":"http://u:p@host"}`, 400, "invalid_server_url"},
		{"empty url", `{"name":"x","url":""}`, 400, "invalid_server_url"},
		{"name taken, any case", `{"name":"PARK","url":"http://other"}`, 409, "server_name_taken"},
		{"address taken, normalized", `{"name":"other","url":"HTTP://A:2511/"}`, 409, "server_url_taken"},
		{"not json", `{nope`, 400, "invalid_request"},
		{"wrong types", `{"name":1,"url":2}`, 400, "invalid_request"},
	}
	for _, c := range cases {
		code, ctype, body := do(t, f.handler, http.MethodPost, "/servers", c.body)
		var p problemBody
		_ = json.Unmarshal(body, &p)
		if code != c.status || ctype != "application/problem+json" || p.Code != c.code || p.Status != c.status || p.Detail == "" {
			t.Errorf("%s: %d %s %s", c.label, code, ctype, body)
			continue
		}
		assertMatches(t, problem, body)
	}
}

func TestRemoveGivesNoContentThenNotFound(t *testing.T) {
	f := setup(t, memory.NewRegistry(), prober{})
	_, _, body := do(t, f.handler, http.MethodPost, "/servers", `{"name":"park","url":"http://a"}`)
	var created struct{ ID string }
	_ = json.Unmarshal(body, &created)
	if code, _, body := do(t, f.handler, http.MethodDelete, "/servers/"+created.ID, ""); code != http.StatusNoContent || len(body) != 0 {
		t.Fatalf("remove: %d %s", code, body)
	}
	code, ctype, body := do(t, f.handler, http.MethodDelete, "/servers/"+created.ID, "")
	var p problemBody
	_ = json.Unmarshal(body, &p)
	if code != http.StatusNotFound || ctype != "application/problem+json" || p.Code != "server_not_found" {
		t.Fatalf("second remove: %d %s %s", code, ctype, body)
	}
	assertMatches(t, problem, body)
}

func TestAnUnreadableRegistryIsAnInternalErrorThatLeaksNothingButIsLogged(t *testing.T) {
	f := setup(t, brokenRegistry{memory.NewRegistry()}, prober{})
	code, _, body := do(t, f.handler, http.MethodGet, "/servers", "")
	var p problemBody
	_ = json.Unmarshal(body, &p)
	if code != http.StatusInternalServerError || p.Code != "internal_error" {
		t.Fatalf("%d %s", code, body)
	}
	assertMatches(t, problem, body)
	if strings.Contains(string(body), "secret") || strings.Contains(string(body), "permission") {
		t.Fatalf("the response shows the cause: %s", body)
	}
	if !strings.Contains(f.logs.String(), "permission denied") {
		t.Fatalf("the cause is not in the log: %s", f.logs.String())
	}
}

func TestOnlyTheServersRoutesAreServed(t *testing.T) {
	f := setup(t, memory.NewRegistry(), prober{})
	if code, _, _ := do(t, f.handler, http.MethodGet, "/runs", ""); code != http.StatusNotFound {
		t.Fatalf("/runs belongs to the runs context: %d", code)
	}
}
