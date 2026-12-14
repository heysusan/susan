package httpapi_test

import (
	"encoding/json"
	"log/slog"
	"net/http/httptest"
	"reflect"
	"testing"
	"time"

	"github.com/gplanchat/susan/internal/projects/application"
	"github.com/gplanchat/susan/internal/projects/domain"
	"github.com/gplanchat/susan/internal/projects/infrastructure/memory"
	"github.com/gplanchat/susan/internal/projects/ui/httpapi"
)

type conversationEntry struct {
	Kind    string     `json:"kind"`
	Request string     `json:"request"`
	Text    string     `json:"text"`
	At      *time.Time `json:"at"`
	Options []string   `json:"options"`
}

func readConversation(t *testing.T, r *rig, run string) []conversationEntry {
	t.Helper()
	status, body, _ := r.do(t, "GET", "/runs/"+run+"/conversation", nil)
	if status != 200 {
		t.Fatalf("conversation de %s : %d %s", run, status, body)
	}
	assertMatches(t, "/components/schemas/Conversation", body)
	var c struct {
		Entries []conversationEntry `json:"entries"`
	}
	if err := json.Unmarshal(body, &c); err != nil {
		t.Fatalf("corps illisible : %v %s", err, body)
	}
	return c.Entries
}

// newOwnRootRunBench builds a server whose RunItems maps r9 to item-1 while run_links holds no row for r9.
func newOwnRootRunBench(t *testing.T) *rig {
	t.Helper()
	store := memory.New()
	res := &resumer{}
	svc := &application.Service{
		Items: store.Items(), Requests: store.Requests(), Confirmations: store.Confirmations(), IDs: &fixedIDs{},
		Facts:     application.CombineFacts{noFacts{}, application.ConfirmationFacts{Confirmations: store.Confirmations()}},
		Validator: validator{"add-auth": true}, Resumer: res, States: store.States(), Notifier: quiet{},
		RunItems: runItems{"run-1": "item-1", "r9": "item-1"}, Links: store.Links(),
		Settings: application.Settings{
			BaseURL: "https://factory.example", AgentTickets: 1,
			Delays: map[domain.RequestKind]time.Duration{domain.Decision: time.Hour, domain.Validation: 24 * time.Hour, domain.FailureTriage: time.Hour},
		},
		Now: func() time.Time { return now }, Log: slog.New(slog.DiscardHandler),
	}
	rl := &relay{}
	server := httpapi.NewServer(svc, tokens{"r9": "token-r9"}, rl, slog.New(slog.DiscardHandler))
	server.Roots = store.Links()
	srv := httptest.NewServer(server.Handler())
	t.Cleanup(srv.Close)
	return &rig{svc: svc, srv: srv, store: store, relay: rl, resumer: res}
}

// Scenario "Question and answer".
func TestConversationQuestionAndAnswer(t *testing.T) {
	r := newRig(t)
	r.do(t, "POST", "/items", map[string]any{"type": "Task", "title": "t", "priority": "P1"})
	asked := time.Date(2026, 11, 2, 10, 0, 0, 0, time.UTC)
	answered := time.Date(2026, 11, 2, 10, 2, 0, 0, time.UTC)

	r.svc.Now = func() time.Time { return asked }
	status, body, _ := r.do(t, "POST", "/runs/run-1/requests", map[string]any{
		"run_id": "run-1", "kind": "decision", "question": "Which option?", "options": []string{"A", "B"}, "recommended": "A", "resume_step": "check",
	}, runAuth...)
	if status != 201 {
		t.Fatalf("dépôt : %d %s", status, body)
	}
	r.doRaw(t, "PUT", "/runs/run-1/state", []byte(`{"id":"x"}`), runAuth...) // nexus-collector sends the file when awf stops
	r.svc.Now = func() time.Time { return answered }
	status, body, _ = r.do(t, "POST", "/requests/run-1%2Fcheck/answer", map[string]any{"answer": "B"})
	if status != 202 {
		t.Fatalf("réponse : %d %s", status, body)
	}

	entries := readConversation(t, r, "run-1")
	if len(entries) != 2 {
		t.Fatalf("entrées : %+v, attendu 2", entries)
	}
	q, a := entries[0], entries[1]
	if q.Kind != "question" || q.Request != "run-1/check" || q.Text != "Which option?" || !reflect.DeepEqual(q.Options, []string{"A", "B"}) {
		t.Errorf("question : %+v", q)
	}
	if q.At == nil || !q.At.Equal(asked) {
		t.Errorf("heure de la question : %v, attendu %v", q.At, asked)
	}
	if a.Kind != "answer" || a.Request != "run-1/check" || a.Text != "B" {
		t.Errorf("réponse : %+v", a)
	}
	if a.At == nil || !a.At.Equal(answered) {
		t.Errorf("heure de la réponse : %v, attendu %v", a.At, answered)
	}
}

// Scenario "Question of a run with no entry in run_links (its own root)".
func TestConversationOfAnUnlinkedRun(t *testing.T) {
	r := newOwnRootRunBench(t)
	if status, body, _ := r.do(t, "POST", "/items", map[string]any{"type": "Task", "title": "t", "priority": "P1"}); status != 201 {
		t.Fatalf("création de item-1 : %d %s", status, body)
	}
	status, body, _ := r.do(t, "POST", "/runs/r9/requests", map[string]any{
		"run_id": "r9", "kind": "decision", "question": "Which option?", "options": []string{"A", "B"}, "resume_step": "check",
	}, "Authorization", "Bearer token-r9")
	if status != 201 {
		t.Fatalf("dépôt : %d %s", status, body)
	}

	r.doRaw(t, "PUT", "/runs/r9/state", []byte(`{"id":"x"}`), "Authorization", "Bearer token-r9")

	entries := readConversation(t, r, "r9")
	if len(entries) != 1 || entries[0].Kind != "question" || entries[0].Request != "r9/check" {
		t.Fatalf("avant la réponse : %+v, attendu une question r9/check", entries)
	}

	status, body, _ = r.do(t, "POST", "/requests/r9%2Fcheck/answer", map[string]any{"answer": "B"})
	if status != 202 {
		t.Fatalf("réponse : %d %s", status, body)
	}
	entries = readConversation(t, r, "r9")
	if len(entries) != 2 || entries[0].Kind != "question" || entries[1].Kind != "answer" || entries[1].Request != "r9/check" || entries[1].Text != "B" {
		t.Errorf("après la réponse : %+v, attendu la question puis la réponse B", entries)
	}
}
