package httpapi_test

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"testing"

	"github.com/gplanchat/susan/internal/projects/application"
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

// countingResumer counts the resumptions ordered through Resume.
type countingResumer struct{ calls int }

func (c *countingResumer) Resume(context.Context, application.ResumeOrder) error {
	c.calls++
	return nil
}

// openQuestion files the question run-1/check of deposit and gives the rig a countingResumer.
func openQuestion(t *testing.T) (*rig, *countingResumer) {
	t.Helper()
	r := newRig(t)
	counter := &countingResumer{}
	r.svc.Resumer = counter
	if status, body, _ := r.do(t, "POST", "/items", idea); status != 201 {
		t.Fatalf("creation: %d %s, want 201", status, body)
	}
	if status, body := deposit(r, t, runAuth...); status != 201 {
		t.Fatalf("deposit: %d %s, want 201", status, body)
	}
	r.doRaw(t, "PUT", "/runs/run-1/state", []byte(`{"id":"x"}`), runAuth...)
	return r, counter
}

func openRequests(t *testing.T, r *rig) int {
	t.Helper()
	open, err := r.store.Requests().Open(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return len(open)
}

var answerA = map[string]any{"answer": "A"}

// Scenario: Cross-site answer (dashboard-api « Cross-site guard on the answer and the conversation »).
func TestCrossSiteAnswerAnswers403(t *testing.T) {
	for _, header := range [][]string{
		{"Origin", "https://example.com"},
		{"Origin", "null"},
		{"Sec-Fetch-Site", "cross-site"},
	} {
		t.Run("an answer with "+header[0]+": "+header[1]+" answers 403, the request stays open and nothing resumes", func(t *testing.T) {
			r, counter := openQuestion(t)

			status, body := r.onHost(t, workstation, "POST", "/requests/run-1%2Fcheck/answer", answerA, header...)
			problemOf(t, status, body, 403, "cross_site_request")
			if n := openRequests(t, r); n != 1 {
				t.Errorf("%d open requests after a cross-site answer, want 1", n)
			}
			if counter.calls != 0 {
				t.Errorf("the resumer received %d calls after a cross-site answer, want 0", counter.calls)
			}
		})
	}
}

// Scenario: Same-origin answer and read (dashboard-api « Cross-site guard on the answer and the conversation »).
func TestSameOriginAnswerPasses(t *testing.T) {
	r, _ := openQuestion(t)

	status, body := r.onHost(t, workstation, "POST", "/requests/run-1%2Fcheck/answer", answerA,
		"Origin", "http://"+workstation, "Sec-Fetch-Site", "same-origin")
	if status != 202 {
		t.Fatalf("answer: %d %s, want 202", status, body)
	}
	if n := openRequests(t, r); n != 0 {
		t.Errorf("%d open requests after a same-origin answer, want 0", n)
	}
}

// Scenario: Client outside a browser (dashboard-api « Cross-site guard on the answer and the conversation »).
func TestHeaderlessAnswerPasses(t *testing.T) {
	r, _ := openQuestion(t)

	if status, body := r.onHost(t, workstation, "POST", "/requests/run-1%2Fcheck/answer", answerA); status != 202 {
		t.Fatalf("answer: %d %s, want 202", status, body)
	}
}

// conversationEntries reads the entries of a conversation body.
func conversationEntries(t *testing.T, body []byte) []conversationEntry {
	t.Helper()
	var c struct {
		Entries []conversationEntry `json:"entries"`
	}
	if err := json.Unmarshal(body, &c); err != nil {
		t.Fatalf("body is not a conversation: %v %s", err, body)
	}
	return c.Entries
}

// Scenario: Cross-site conversation read (dashboard-api « Cross-site guard on the answer and the conversation »).
func TestCrossSiteConversationReadAnswers403(t *testing.T) {
	for _, header := range [][]string{
		{"Sec-Fetch-Site", "cross-site"},
		{"Origin", "https://example.com"},
	} {
		t.Run("a conversation read with "+header[0]+": "+header[1]+" answers 403 and holds no entry", func(t *testing.T) {
			r, _ := openQuestion(t)

			status, body := r.onHost(t, workstation, "GET", "/runs/run-1/conversation", nil, header...)
			problemOf(t, status, body, 403, "cross_site_request")
			if bytes.Contains(body, []byte(`"entries"`)) {
				t.Errorf("the 403 body holds conversation entries: %s", body)
			}
		})
	}
}

// Scenario: Same-origin answer and read (dashboard-api « Cross-site guard on the answer and the conversation »).
func TestSameOriginConversationReadPasses(t *testing.T) {
	r, _ := openQuestion(t)

	status, body := r.onHost(t, workstation, "GET", "/runs/run-1/conversation", nil,
		"Origin", "http://"+workstation, "Sec-Fetch-Site", "same-origin")
	if status != 200 {
		t.Fatalf("conversation: %d %s, want 200", status, body)
	}
	if n := len(conversationEntries(t, body)); n != 1 {
		t.Errorf("the conversation holds %d entries, want 1", n)
	}
}

// Scenario: Client outside a browser (dashboard-api « Cross-site guard on the answer and the conversation »).
func TestHeaderlessConversationReadPasses(t *testing.T) {
	r, _ := openQuestion(t)

	status, body := r.onHost(t, workstation, "GET", "/runs/run-1/conversation", nil)
	if status != 200 {
		t.Fatalf("conversation: %d %s, want 200", status, body)
	}
	if n := len(conversationEntries(t, body)); n != 1 {
		t.Errorf("the conversation holds %d entries, want 1", n)
	}
}

// A GET outside the conversation passes as before (design D4).
func TestCrossSiteGetElsewherePasses(t *testing.T) {
	r := newRig(t)

	if status, body := r.onHost(t, workstation, "GET", "/items", nil, "Sec-Fetch-Site", "cross-site"); status != 200 {
		t.Fatalf("list: %d %s, want 200", status, body)
	}
}
