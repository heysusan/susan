package httpapi_test

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"testing"
)

const workstation = "127.0.0.1:8090"

// onHost sends the request with the given Host and headers (name, value pairs), as a browser or a client outside a
// browser does through that address.
func (r *rig) onHost(t *testing.T, host, method, path string, body any, headers ...string) (int, []byte) {
	t.Helper()
	var reader io.Reader
	if body != nil {
		raw, _ := json.Marshal(body)
		reader = bytes.NewReader(raw)
	}
	req, _ := http.NewRequest(method, r.srv.URL+path, reader)
	req.Host = host
	req.Header.Set("Content-Type", "application/json")
	for i := 0; i+1 < len(headers); i += 2 {
		req.Header.Set(headers[i], headers[i+1])
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	out, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, out
}

func itemCount(t *testing.T, r *rig) int {
	t.Helper()
	status, body, _ := r.do(t, "GET", "/items", nil)
	if status != 200 {
		t.Fatalf("list: %d %s, want 200", status, body)
	}
	var list struct {
		Items []map[string]any `json:"items"`
	}
	if err := json.Unmarshal(body, &list); err != nil {
		t.Fatalf("body is not an item list: %s", body)
	}
	return len(list.Items)
}

var idea = map[string]any{"type": "Task", "title": "Add authentication", "priority": "P1", "change": "add-auth"}

// Scenario: Cross-origin request on the workstation (project-items « Cross-site write answered 403 »).
func TestCrossSiteWritesAnswer403(t *testing.T) {
	for _, origin := range []string{"https://example.com", "null"} {
		t.Run("a POST /items with Origin "+origin+" answers 403 and creates no item", func(t *testing.T) {
			r := newRig(t)

			status, body := r.onHost(t, workstation, "POST", "/items", idea, "Origin", origin)
			problemOf(t, status, body, 403, "cross_site_request")
			if n := itemCount(t, r); n != 0 {
				t.Errorf("the list holds %d items after a cross-site write, want 0", n)
			}
		})
	}

	t.Run("a cross-site confirmation or run start answers 403 and changes nothing", func(t *testing.T) {
		r := newRig(t)
		st := &starter{}
		r.svc.Runs, r.svc.Links = st, r.store.Links()
		if status, body, _ := r.do(t, "POST", "/items", idea); status != 201 {
			t.Fatalf("creation: %d %s, want 201", status, body)
		}

		status, body := r.onHost(t, workstation, "POST", "/items/item-1/confirmation", nil, "Sec-Fetch-Site", "cross-site")
		problemOf(t, status, body, 403, "cross_site_request")
		_, detail, _ := r.do(t, "GET", "/items/item-1", nil)
		if got := objectOf(t, detail)["status"]; got != "backlog" {
			t.Errorf("the item is %v after a cross-site confirmation, want backlog", got)
		}

		status, body = r.onHost(t, workstation, "POST", "/items/item-1/runs",
			map[string]any{"project": "susan", "workflow": "flow-propose"}, "Sec-Fetch-Site", "cross-site")
		problemOf(t, status, body, 403, "cross_site_request")
		if st.spec.Workflow != "" {
			t.Errorf("the starter received %+v after a cross-site start, want nothing", st.spec)
		}
	})
}

// Scenarios: Page of the dashboard; Client outside a browser (project-items « Cross-site write answered 403 »).
func TestCrossSiteSameOriginAndHeaderlessPass(t *testing.T) {
	t.Run("a same-origin POST /items from the dashboard page creates the item", func(t *testing.T) {
		r := newRig(t)

		status, body := r.onHost(t, workstation, "POST", "/items", idea,
			"Origin", "http://"+workstation, "Sec-Fetch-Site", "same-origin")
		if status != 201 {
			t.Fatalf("creation: %d %s, want 201", status, body)
		}
		if n := itemCount(t, r); n != 1 {
			t.Errorf("the list holds %d items, want 1", n)
		}
	})

	t.Run("a request without Origin nor Sec-Fetch-Site through the ingress starts the run", func(t *testing.T) {
		r := newRig(t)
		st := &starter{}
		r.svc.Runs, r.svc.Links = st, r.store.Links()
		if status, body, _ := r.do(t, "POST", "/items", idea); status != 201 {
			t.Fatalf("creation: %d %s, want 201", status, body)
		}

		status, body := r.onHost(t, "dashboard.nexus.kube.home", "POST", "/items/item-1/runs",
			map[string]any{"project": "susan", "workflow": "flow-propose"})
		if status != 201 || st.spec.Workflow != "flow-propose" {
			t.Fatalf("start: %d %s, starter %+v, want 201 and flow-propose", status, body, st.spec)
		}
	})

	t.Run("a cross-origin GET /items answers 200", func(t *testing.T) {
		r := newRig(t)

		if status, body := r.onHost(t, workstation, "GET", "/items", nil, "Origin", "https://example.com"); status != 200 {
			t.Fatalf("list: %d %s, want 200", status, body)
		}
	})

	t.Run("a cross-origin POST /runs/{id}/requests is not checked", func(t *testing.T) {
		r := newRig(t)

		status, body := r.onHost(t, workstation, "POST", "/runs/run-1/requests",
			map[string]any{"kind": "question", "title": "t", "body": "b", "resume_from": "decide"},
			"Authorization", "Bearer secret-token", "Origin", "https://example.com", "Sec-Fetch-Site", "cross-site")
		if status == 403 || status == 401 || status >= 500 {
			t.Fatalf("request: %d %s, want it handled as before", status, body)
		}
	})
}
