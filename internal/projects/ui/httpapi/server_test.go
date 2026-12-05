package httpapi_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/santhosh-tekuri/jsonschema/v6"
	"gopkg.in/yaml.v3"

	"github.com/gplanchat/susan/cmd/nexus-dashboard/wiring"

	"github.com/gplanchat/susan/internal/projects/application"
	"github.com/gplanchat/susan/internal/projects/domain"
	"github.com/gplanchat/susan/internal/projects/infrastructure/memory"
	"github.com/gplanchat/susan/internal/projects/ui/httpapi"
)

var now = time.Date(2026, 11, 2, 9, 0, 0, 0, time.UTC)

type tokens map[string]string

func (t tokens) Valid(run, token string) bool { return t[run] != "" && t[run] == token }

type relay struct {
	mu     sync.Mutex
	usages []httpapi.RunUsage
	known  map[string]bool
}

func (r *relay) Usage(_ context.Context, run string, u httpapi.RunUsage) (bool, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.usages = append(r.usages, u)
	return r.known[run], nil
}

type fixedIDs struct{ n int }

func (f *fixedIDs) New() string { f.n++; return "item-" + string(rune('0'+f.n)) }

type validator map[string]bool

func (v validator) Valid(_ context.Context, _, change string) (bool, error) { return v[change], nil }

type runItems map[domain.RunID]domain.ItemID

func (r runItems) ItemOf(_ context.Context, run domain.RunID) (domain.ItemID, bool, error) {
	id, ok := r[run]
	return id, ok, nil
}

type resumer struct{ err error }

func (r *resumer) Resume(context.Context, application.ResumeOrder) error { return r.err }

type quiet struct{}

func (quiet) Notify(context.Context, application.Notification) error { return nil }

type noFacts struct{}

func (noFacts) Facts(context.Context, *domain.Item) (domain.Evidence, error) {
	return domain.Evidence{}, nil
}

type rig struct {
	svc     *application.Service
	srv     *httptest.Server
	store   *memory.Store
	relay   *relay
	resumer *resumer
	logs    *bytes.Buffer
}

func newRig(t *testing.T) *rig {
	t.Helper()
	store, logs := memory.New(), &bytes.Buffer{}
	res := &resumer{}
	svc := &application.Service{
		Items: store.Items(), Requests: store.Requests(), Confirmations: store.Confirmations(), IDs: &fixedIDs{},
		Facts:     application.CombineFacts{noFacts{}, application.ConfirmationFacts{Confirmations: store.Confirmations()}},
		Validator: validator{"add-auth": true}, Resumer: res, States: store.States(), Notifier: quiet{}, RunItems: runItems{"run-1": "item-1"},
		Settings: application.Settings{
			BaseURL: "https://factory.example", AgentTickets: 1,
			Delays: map[domain.RequestKind]time.Duration{domain.Decision: time.Hour, domain.Validation: 24 * time.Hour, domain.FailureTriage: time.Hour},
		},
		Now: func() time.Time { return now }, Log: slog.New(slog.DiscardHandler),
	}
	rl := &relay{known: map[string]bool{"run-1": true}}
	server := httpapi.NewServer(svc, tokens{"run-1": "secret-token", "run-2": "token-2"}, rl, slog.New(slog.NewTextHandler(logs, nil)))
	server.Roots = store.Links()
	server.OperatorAuth = tokens{"run-1": "operator-identity"}
	_ = store.Links().Link(context.Background(), "run-1", "item-1", "run-1", domain.WorkRun)
	_ = store.Links().Link(context.Background(), "run-2", "item-1", "run-1", domain.WorkRun) // run-2 resumes run-1
	srv := httptest.NewServer(server.Handler())
	t.Cleanup(srv.Close)
	return &rig{svc: svc, srv: srv, store: store, relay: rl, resumer: res, logs: logs}
}

func (r *rig) do(t *testing.T, method, path string, body any, headers ...string) (int, []byte, http.Header) {
	t.Helper()
	var reader io.Reader
	if body != nil {
		raw, _ := json.Marshal(body)
		reader = bytes.NewReader(raw)
	}
	req, _ := http.NewRequest(method, r.srv.URL+path, reader)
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
	return resp.StatusCode, out, resp.Header
}

func problemOf(t *testing.T, status int, body []byte, wantStatus int, wantCode string) map[string]any {
	t.Helper()
	var p map[string]any
	_ = json.Unmarshal(body, &p)
	if status != wantStatus || p["code"] != wantCode {
		t.Fatalf("statut %d code %v (attendu %d %s) : %s", status, p["code"], wantStatus, wantCode, body)
	}
	assertMatches(t, "/components/schemas/Problem", body)
	return p
}

func schemaFor(t *testing.T, pointer string) *jsonschema.Schema {
	t.Helper()
	raw, err := os.ReadFile("../../../../api/openapi.yaml")
	if err != nil {
		t.Fatal(err)
	}
	var doc any
	if err := yaml.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	asJSON, _ := json.Marshal(doc)
	parsed, err := jsonschema.UnmarshalJSON(bytes.NewReader(asJSON))
	if err != nil {
		t.Fatal(err)
	}
	c := jsonschema.NewCompiler()
	c.AssertFormat()
	if err := c.AddResource("openapi.json", parsed); err != nil {
		t.Fatal(err)
	}
	schema, err := c.Compile("openapi.json#" + pointer)
	if err != nil {
		t.Fatal(err)
	}
	return schema
}

func assertMatches(t *testing.T, pointer string, body []byte) {
	t.Helper()
	value, err := jsonschema.UnmarshalJSON(bytes.NewReader(body))
	if err != nil {
		t.Fatalf("le corps n'est pas du JSON : %v", err)
	}
	if err := schemaFor(t, pointer).Validate(value); err != nil {
		t.Fatalf("le corps ne respecte pas %s : %v\n%s", pointer, err, body)
	}
}

func TestAPersonCreatesAnItemListsItAndReadsItsDetail(t *testing.T) {
	r := newRig(t)

	status, body, _ := r.do(t, "POST", "/items", map[string]any{"type": "Task", "title": "Ajouter l'authentification", "priority": "P1", "change": "add-auth"})
	if status != 201 {
		t.Fatalf("création : %d %s", status, body)
	}
	assertMatches(t, "/components/schemas/Item", body)
	var created map[string]any
	_ = json.Unmarshal(body, &created)
	if created["status"] != "backlog" || created["blocked"] != false || created["creator"].(map[string]any)["kind"] != "human" {
		t.Errorf("item créé : %v", created)
	}

	status, body, _ = r.do(t, "GET", "/items?status=backlog&type=Task", nil)
	assertMatches(t, "/components/schemas/ItemList", body)
	if status != 200 || !strings.Contains(string(body), "Ajouter l'authentification") {
		t.Errorf("liste : %d %s", status, body)
	}
	status, body, _ = r.do(t, "GET", "/items/item-1", nil)
	assertMatches(t, "/components/schemas/ItemDetail", body)
	if status != 200 {
		t.Errorf("détail : %d %s", status, body)
	}
	status, body, _ = r.do(t, "GET", "/items/nope", nil)
	problemOf(t, status, body, 404, "item_not_found")
}

func TestAnInvalidItemIsRefusedWithAReadableCause(t *testing.T) {
	r := newRig(t)
	for name, c := range map[string]struct {
		body map[string]any
	}{
		"type inconnu":      {map[string]any{"type": "Story", "title": "x", "priority": "P1"}},
		"priorité inconnue": {map[string]any{"type": "Task", "title": "x", "priority": "P9"}},
		"titre vide":        {map[string]any{"type": "Task", "title": " ", "priority": "P1"}},
	} {
		status, body, _ := r.do(t, "POST", "/items", c.body)
		if status == 400 {
			var p map[string]any
			_ = json.Unmarshal(body, &p)
			if p["code"] != "invalid_item" && p["code"] != "invalid_request" {
				t.Errorf("%s : %s", name, body)
			}
			continue
		}
		t.Errorf("%s : statut %d %s", name, status, body)
	}
}

func TestAnAgentCreatesABugWithItsRunTokenWithinTheCapAndNothingElse(t *testing.T) {
	r := newRig(t)
	agent := []string{"X-Nexus-Run", "run-1", "Authorization", "Bearer secret-token"}

	status, body, _ := r.do(t, "POST", "/items", map[string]any{"type": "Task", "title": "t", "priority": "P1"}, agent...)
	problemOf(t, status, body, 403, "agent_type_forbidden")

	status, body, _ = r.do(t, "POST", "/items", map[string]any{"type": "Bug", "title": "b", "priority": "P0"}, agent...)
	if status != 201 {
		t.Fatalf("Bug : %d %s", status, body)
	}
	var bug map[string]any
	_ = json.Unmarshal(body, &bug)
	if c := bug["creator"].(map[string]any); c["kind"] != "agent" || c["name"] != "run-1" {
		t.Errorf("créateur : %v", c)
	}
	status, body, _ = r.do(t, "POST", "/items", map[string]any{"type": "Spike", "title": "s", "priority": "P2"}, agent...)
	p := problemOf(t, status, body, 403, "agent_cap_reached")
	if p["cap"] != float64(1) {
		t.Errorf("le plafond n'est pas indiqué : %v", p)
	}
}

func TestAnAgentWithAWrongOrMissingTokenIsRefusedAndTheTokenIsNeverEchoed(t *testing.T) {
	r := newRig(t)
	for name, headers := range map[string][]string{
		"mauvais jeton": {"X-Nexus-Run", "run-1", "Authorization", "Bearer wrong-token-value"},
		"sans jeton":    {"X-Nexus-Run", "run-1"},
		"autre run":     {"X-Nexus-Run", "run-2", "Authorization", "Bearer secret-token"},
	} {
		status, body, _ := r.do(t, "POST", "/items", map[string]any{"type": "Bug", "title": "b", "priority": "P0"}, headers...)
		problemOf(t, status, body, 401, "unauthorized")
		if strings.Contains(string(body), "wrong-token-value") || strings.Contains(string(body), "secret-token") {
			t.Errorf("%s : le jeton est dans la réponse : %s", name, body)
		}
	}
	if strings.Contains(r.logs.String(), "wrong-token-value") {
		t.Errorf("le jeton est dans le journal : %s", r.logs.String())
	}
}

func TestYouConfirmAnItemAndTheErrorsTellWhy(t *testing.T) {
	r := newRig(t)
	r.do(t, "POST", "/items", map[string]any{"type": "Task", "title": "t", "priority": "P1", "change": "add-auth"})
	r.do(t, "POST", "/items", map[string]any{"type": "Task", "title": "cassé", "priority": "P1", "change": "broken"})
	r.do(t, "POST", "/items", map[string]any{"type": "Task", "title": "sans change", "priority": "P1"})

	status, body, _ := r.do(t, "POST", "/items/item-1/confirmation", nil)
	assertMatches(t, "/components/schemas/Item", body)
	var item map[string]any
	_ = json.Unmarshal(body, &item)
	if status != 200 || item["status"] != "ready" {
		t.Fatalf("confirmation : %d %s", status, body)
	}
	status, body, _ = r.do(t, "POST", "/items/item-1/confirmation", nil)
	problemOf(t, status, body, 409, "not_in_backlog")
	status, body, _ = r.do(t, "POST", "/items/item-2/confirmation", nil)
	problemOf(t, status, body, 422, "change_not_valid")
	status, body, _ = r.do(t, "POST", "/items/item-3/confirmation", nil)
	problemOf(t, status, body, 422, "change_missing")
	status, body, _ = r.do(t, "POST", "/items/nope/confirmation", nil)
	problemOf(t, status, body, 404, "item_not_found")
}

func deposit(r *rig, t *testing.T, headers ...string) (int, []byte) {
	t.Helper()
	status, body, _ := r.do(t, "POST", "/runs/run-1/requests", map[string]any{
		"run_id": "run-1", "kind": "decision", "question": "A ou B ?", "options": []string{"A", "B"}, "recommended": "A", "resume_step": "check",
	}, headers...)
	return status, body
}

var runAuth = []string{"Authorization", "Bearer secret-token"}

func TestARunDepositsAQuestionAnswersItOnceAndTheRunResumes(t *testing.T) {
	r := newRig(t)
	r.do(t, "POST", "/items", map[string]any{"type": "Task", "title": "t", "priority": "P1"})

	status, body := deposit(r, t, runAuth...)
	if status != 201 {
		t.Fatalf("dépôt : %d %s", status, body)
	}
	assertMatches(t, "/components/schemas/Request", body)
	r.doRaw(t, "PUT", "/runs/run-1/state", []byte(`{"id":"x"}`), runAuth...) // nexus-collector sends the file when awf stops
	status, body = deposit(r, t, runAuth...)
	if status != 200 {
		t.Fatalf("second dépôt de la même question : %d %s", status, body)
	}

	status, body, _ = r.do(t, "GET", "/requests?state=open", nil)
	assertMatches(t, "/components/schemas/RequestList", body)
	if status != 200 || strings.Count(string(body), `"id"`) != 1 {
		t.Fatalf("liste : %d %s", status, body)
	}
	status, body, _ = r.do(t, "GET", "/items/item-1", nil)
	if !strings.Contains(string(body), `"awaiting-answer"`) {
		t.Errorf("l'item n'attend pas la réponse : %s", body)
	}

	status, body, _ = r.do(t, "POST", "/requests/run-1%2Fcheck/answer", map[string]any{"answer": "A"})
	if status != 202 {
		t.Fatalf("réponse : %d %s", status, body)
	}
	assertMatches(t, "/components/schemas/Request", body)
	status, body, _ = r.do(t, "POST", "/requests/run-1%2Fcheck/answer", map[string]any{"answer": "B"})
	problemOf(t, status, body, 409, "request_already_answered")
	status, body, _ = r.do(t, "POST", "/requests/run-1%2Fcheck/answer", map[string]any{"answer": " "})
	if status != 409 && status != 400 {
		t.Errorf("réponse vide : %d %s", status, body)
	}
}

func TestAnEmptyAnswerOnAnOpenRequestIsRefusedAndAFailedResumptionCanBeRetried(t *testing.T) {
	r := newRig(t)
	r.do(t, "POST", "/items", map[string]any{"type": "Task", "title": "t", "priority": "P1"})
	deposit(r, t, runAuth...)
	r.doRaw(t, "PUT", "/runs/run-1/state", []byte(`{"id":"x"}`), runAuth...)

	status, body, _ := r.do(t, "POST", "/requests/run-1%2Fcheck/answer", map[string]any{"answer": " "})
	problemOf(t, status, body, 400, "invalid_request")

	r.resumer.err = io.ErrUnexpectedEOF
	status, body, _ = r.do(t, "POST", "/requests/run-1%2Fcheck/answer", map[string]any{"answer": "A"})
	problemOf(t, status, body, 502, "resume_failed")
	if strings.Contains(string(body), "unexpected EOF") {
		t.Errorf("la cause interne est dans la réponse : %s", body)
	}
	r.resumer.err = nil
	status, _, _ = r.do(t, "POST", "/requests/run-1%2Fcheck/resumption", nil)
	if status != 202 {
		t.Errorf("nouvelle tentative : %d", status)
	}
	status, body, _ = r.do(t, "POST", "/requests/nope/resumption", nil)
	problemOf(t, status, body, 404, "request_not_found")
}

func TestADepositIsRefusedWithoutTheRunTokenOrWithAnIncompleteBody(t *testing.T) {
	r := newRig(t)
	r.do(t, "POST", "/items", map[string]any{"type": "Task", "title": "t", "priority": "P1"})

	status, body := deposit(r, t)
	problemOf(t, status, body, 401, "unauthorized")

	status, body, _ = r.do(t, "POST", "/runs/run-1/requests", map[string]any{"run_id": "run-1", "kind": "decision", "question": "?", "resume_step": ""}, runAuth...)
	problemOf(t, status, body, 400, "invalid_ask")
	status, body, _ = r.do(t, "POST", "/runs/run-1/requests", map[string]any{"run_id": "run-1", "kind": "information", "question": "?", "resume_step": "x"}, runAuth...)
	problemOf(t, status, body, 400, "invalid_ask")
	status, body, _ = r.do(t, "POST", "/runs/run-1/requests", map[string]any{"run_id": "run-9", "kind": "decision", "question": "?", "resume_step": "x"}, runAuth...)
	problemOf(t, status, body, 400, "invalid_request")
	if open, _ := r.store.Requests().Open(context.Background()); len(open) != 0 {
		t.Errorf("des demandes refusées sont enregistrées : %d", len(open))
	}
}

func TestUsageIsRelayedWithTheRunTokenAndAnUnknownRunIsNotFound(t *testing.T) {
	r := newRig(t)

	status, _, _ := r.do(t, "POST", "/runs/run-1/usage", map[string]any{"run_id": "run-1", "step": "green", "total_tokens": 39153, "output_tokens": 39153}, runAuth...)
	if status != 204 || len(r.relay.usages) != 1 || r.relay.usages[0].TotalTokens != 39153 {
		t.Fatalf("jetons : %d %+v", status, r.relay.usages)
	}
	status, body, _ := r.do(t, "POST", "/runs/run-1/usage", map[string]any{"run_id": "run-1", "step": "green", "total_tokens": 1})
	problemOf(t, status, body, 401, "unauthorized")
	r.relay.known["run-1"] = false
	status, body, _ = r.do(t, "POST", "/runs/run-1/usage", map[string]any{"run_id": "run-1", "step": "green", "total_tokens": 1}, runAuth...)
	problemOf(t, status, body, 404, "run_not_found")
}

func (r *rig) doRaw(t *testing.T, method, path string, body []byte, headers ...string) (int, []byte, http.Header) {
	t.Helper()
	var reader io.Reader
	if body != nil {
		reader = bytes.NewReader(body)
	}
	req, _ := http.NewRequest(method, r.srv.URL+path, reader)
	req.Header.Set("Content-Type", "application/octet-stream")
	for i := 0; i+1 < len(headers); i += 2 {
		req.Header.Set(headers[i], headers[i+1])
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	out, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, out, resp.Header
}

func TestTheStateFileOfARunIsStoredAndReturnedByteForByte(t *testing.T) {
	r := newRig(t)
	runAuth := []string{"Authorization", "Bearer secret-token"}
	state := []byte("{\"id\":\"x\"}\x00\xff")

	status, body, _ := r.doRaw(t, "GET", "/runs/run-1/state", nil, runAuth...)
	problemOf(t, status, body, 404, "state_not_found")

	status, _, _ = r.doRaw(t, "PUT", "/runs/run-1/state", state, runAuth...)
	if status != 204 {
		t.Fatalf("PUT : %d", status)
	}
	status, body, header := r.doRaw(t, "GET", "/runs/run-1/state", nil, runAuth...)
	if status != 200 || !bytes.Equal(body, state) || header.Get("Content-Type") != "application/octet-stream" {
		t.Fatalf("GET : %d %q %s", status, body, header.Get("Content-Type"))
	}

	status, _, _ = r.doRaw(t, "PUT", "/runs/run-1/state", []byte("second"), runAuth...)
	if _, body, _ = r.doRaw(t, "GET", "/runs/run-1/state", nil, runAuth...); status != 204 || string(body) != "second" {
		t.Fatalf("remplacement : %d %q", status, body)
	}
}

func TestTheStateFileOperationsNeedTheTokenOfTheRun(t *testing.T) {
	r := newRig(t)
	for _, method := range []string{"PUT", "GET"} {
		status, body, _ := r.doRaw(t, method, "/runs/run-1/state", []byte("x"))
		problemOf(t, status, body, 401, "unauthorized")
		status, body, _ = r.doRaw(t, method, "/runs/run-1/state", []byte("x"), "Authorization", "Bearer wrong")
		problemOf(t, status, body, 401, "unauthorized")
	}
	if state, found, _ := r.store.States().State(context.Background(), "run-1"); found {
		t.Errorf("un fichier a été enregistré sans jeton : %q", state)
	}
}

func TestAnEmptyOrOversizedStateFileIsRefused(t *testing.T) {
	r := newRig(t)
	runAuth := []string{"Authorization", "Bearer secret-token"}

	status, body, _ := r.doRaw(t, "PUT", "/runs/run-1/state", []byte{}, runAuth...)
	problemOf(t, status, body, 400, "invalid_request")
	status, body, _ = r.doRaw(t, "PUT", "/runs/run-1/state", bytes.Repeat([]byte("a"), 8<<20+1), runAuth...)
	problemOf(t, status, body, 400, "invalid_request")
}

func TestAnAnswerBeforeTheStateFileArrivesIsKeptAndResumesOnceTheFileIsSent(t *testing.T) {
	r := newRig(t)
	r.do(t, "POST", "/items", map[string]any{"type": "Task", "title": "t", "priority": "P1"})
	deposit(r, t, runAuth...) // the plugin deposits first; no state file yet

	status, body, _ := r.do(t, "POST", "/requests/run-1%2Fcheck/answer", map[string]any{"answer": "A"})
	problemOf(t, status, body, 502, "resume_failed")

	r.doRaw(t, "PUT", "/runs/run-1/state", []byte(`{"id":"x"}`), runAuth...)
	status, _, _ = r.do(t, "POST", "/requests/run-1%2Fcheck/resumption", nil)
	if status != 202 {
		t.Errorf("reprise après l'envoi du fichier : %d", status)
	}
}

func TestARunThatResumesAnotherAsksAndFetchesStateUnderTheRootRun(t *testing.T) {
	r := newRig(t)
	r.do(t, "POST", "/items", map[string]any{"type": "Task", "title": "t", "priority": "P1"})
	run1, run2 := []string{"Authorization", "Bearer secret-token"}, []string{"Authorization", "Bearer token-2"}
	r.doRaw(t, "PUT", "/runs/run-1/state", []byte("state-of-run-1"), run1...)

	// The resumed pod downloads the state of the chain with its own token.
	status, body, _ := r.doRaw(t, "GET", "/runs/run-2/state", nil, run2...)
	if status != 200 || string(body) != "state-of-run-1" {
		t.Fatalf("état téléchargé par run-2 : %d %q", status, body)
	}
	// Its first question is the second one of the chain, so its answer is reponse_2 and never overwrites reponse_1.
	status, body = deposit(r, t, run1...)
	if status != 201 {
		t.Fatalf("première question : %d %s", status, body)
	}
	raw := map[string]any{"run_id": "run-2", "question_id": "again", "kind": "decision", "question": "Et ensuite ?", "options": []string{"a", "b"}, "resume_step": "next"}
	status, body, _ = r.do(t, "POST", "/runs/run-2/requests", raw, run2...)
	if status != 201 || !strings.Contains(string(body), `"run-1/again"`) || !strings.Contains(string(body), `"sequence":2`) {
		t.Fatalf("seconde question : %d %s", status, body)
	}
	// And the state it sends at its end replaces the one of the chain.
	r.doRaw(t, "PUT", "/runs/run-2/state", []byte("state-after-run-2"), run2...)
	if state, _, _ := r.store.States().State(context.Background(), "run-1"); string(state) != "state-after-run-2" {
		t.Errorf("état de la chaîne : %q", state)
	}
	if _, found, _ := r.store.States().State(context.Background(), "run-2"); found {
		t.Error("un état est rangé sous le run repris")
	}
}

type starter struct {
	spec application.StartSpec
	err  error
}

func (s *starter) Start(_ context.Context, spec application.StartSpec) (application.OperatorRun, error) {
	s.spec = spec
	return application.OperatorRun{ID: "run-7"}, s.err
}
func (*starter) Cancel(context.Context, domain.RunID) error { return nil }

func TestStartingARunForAnItemAnswersTheRunAndAnUnreachableOperatorIsABadGateway(t *testing.T) {
	r := newRig(t)
	st := &starter{}
	r.svc.Runs, r.svc.Links = st, r.store.Links()
	r.do(t, "POST", "/items", map[string]any{"type": "Task", "title": "t", "priority": "P1"})

	status, body, _ := r.do(t, "POST", "/items/item-1/runs", map[string]any{"project": "p", "workflow": "factory/ask", "inputs": map[string]string{"a": "1"}})
	if status != 201 || !strings.Contains(string(body), `"run_id":"run-7"`) || st.spec.Workflow != "factory/ask" || st.spec.Inputs["a"] != "1" {
		t.Fatalf("démarrage : %d %s %+v", status, body, st.spec)
	}
	assertMatches(t, "/components/schemas/StartedRun", body)
	status, body, _ = r.do(t, "POST", "/items/nope/runs", map[string]any{"project": "p", "workflow": "w"})
	problemOf(t, status, body, 404, "item_not_found")
	status, body, _ = r.do(t, "POST", "/items/item-1/runs", map[string]any{"project": "p"})
	problemOf(t, status, body, 400, "invalid_request")
	st.err = io.ErrUnexpectedEOF
	status, body, _ = r.do(t, "POST", "/items/item-1/runs", map[string]any{"project": "p", "workflow": "w"})
	problemOf(t, status, body, 502, "run_not_started")
	if strings.Contains(string(body), "unexpected EOF") {
		t.Errorf("la cause interne est dans la réponse : %s", body)
	}
	// La réponse tait la cause ; le journal la garde, sinon un run refusé ne laisse aucune trace à diagnostiquer.
	if !strings.Contains(r.logs.String(), "unexpected EOF") {
		t.Errorf("la cause du refus manque au journal : %s", r.logs.String())
	}
}

func TestTheOperatorIsAcceptedOnTheRunRoutesWithItsOwnIdentity(t *testing.T) {
	r := newRig(t)
	operator := []string{"Authorization", "Bearer operator-identity"}

	if status, body, _ := r.doRaw(t, "PUT", "/runs/run-1/state", []byte("state"), operator...); status != 204 {
		t.Fatalf("PUT /state : %d %s", status, body)
	}
	if status, body, _ := r.doRaw(t, "GET", "/runs/run-1/state", nil, operator...); status != 200 || string(body) != "state" {
		t.Fatalf("GET /state : %d %q", status, body)
	}
	for path, payload := range map[string]any{
		"/runs/run-1/usage":    map[string]any{"run_id": "run-1", "step": "red", "provider": "anthropic", "model": "m", "total_tokens": 10},
		"/runs/run-1/requests": map[string]any{"kind": "question", "title": "t", "body": "b", "resume_from": "decide"},
	} {
		if status, body, _ := r.do(t, "POST", path, payload, operator...); status == 401 || status >= 500 {
			t.Errorf("POST %s : %d %s", path, status, body)
		}
	}
}

func TestTheIdentityOfTheOperatorIsBoundToTheRunAndACallWithoutIdentityIsRefused(t *testing.T) {
	r := newRig(t)
	for _, headers := range [][]string{nil, {"Authorization", "Bearer operator-identity"}} {
		// run-2 has no operator identity in this rig: the one of run-1 does not open it.
		path := "/runs/run-2/state"
		if headers == nil {
			path = "/runs/run-1/state"
		}
		for _, sub := range []string{"/state", "/usage", "/requests"} {
			target := strings.TrimSuffix(path, "/state") + sub
			method := "POST"
			if sub == "/state" {
				method = "PUT"
			}
			status, body, _ := r.doRaw(t, method, target, []byte("{}"), headers...)
			problemOf(t, status, body, 401, "unauthorized")
		}
	}
}

func TestTheDashboardNoLongerTakesTheEventsOfARun(t *testing.T) {
	r := newRig(t)

	status, _, _ := r.do(t, "POST", "/runs/run-1/events", map[string]any{"type": "step.started", "step": "red"}, "Authorization", "Bearer secret-token")

	if status != 404 && status != 405 {
		t.Errorf("got %d: the events of a run reach the operator by the stream of the run, not by the dashboard", status)
	}
}

// refused stands for the error of the operator client when the operator answers with its error document.
type refused struct{ code, title, hint string }

func (*refused) Error() string                       { return "The operator refused the call." }
func (r *refused) Refusal() (string, string, string) { return r.code, r.title, r.hint }

// A run whose repository the dashboard cannot read is not started: the problem carries the code of the dashboard, with a title
// and a hint for the person.
func TestARepositoryTheDashboardCannotReadReachesThePersonInTheProblem(t *testing.T) {
	r := newRig(t)
	st := &starter{err: &wiring.RepositoryUnreadableError{Repository: "heysusan/susan-dev", Branch: "main"}}
	r.svc.Runs, r.svc.Links = st, r.store.Links()
	r.do(t, "POST", "/items", map[string]any{"type": "Task", "title": "t", "priority": "P1"})
	status, body, _ := r.do(t, "POST", "/items/item-1/runs", map[string]any{"project": "susan", "workflow": "w"})
	p := problemOf(t, status, body, 502, "run_not_started")
	refusal, _ := p["refusal"].(map[string]any)
	if refusal["code"] != "repository_unreadable" || refusal["title"] == "" || refusal["hint"] == "" {
		t.Errorf("refusal = %v", p["refusal"])
	}
}

// Spec dashboard-api « Refus de l'opérateur dans le document de problème » : la réponse porte le code, le titre et l'indice
// de l'opérateur, au démarrage comme à la reprise.
func TestARefusalOfTheOperatorReachesThePersonInTheProblem(t *testing.T) {
	r := newRig(t)
	st := &starter{err: &refused{"credentials_missing", "Identifiants du projet manquants", "Créez le fichier forge-token du projet p."}}
	r.svc.Runs, r.svc.Links = st, r.store.Links()
	r.do(t, "POST", "/items", map[string]any{"type": "Task", "title": "t", "priority": "P1"})
	status, body, _ := r.do(t, "POST", "/items/item-1/runs", map[string]any{"project": "p", "workflow": "w"})
	p := problemOf(t, status, body, 502, "run_not_started")
	want := map[string]any{"code": "credentials_missing", "title": "Identifiants du projet manquants", "hint": "Créez le fichier forge-token du projet p."}
	if !reflect.DeepEqual(p["refusal"], want) {
		t.Errorf("refusal = %v", p["refusal"])
	}

	deposit(r, t, runAuth...)
	r.doRaw(t, "PUT", "/runs/run-1/state", []byte(`{"id":"x"}`), runAuth...)
	r.resumer.err = fmt.Errorf("resume: %w", &refused{"credentials_missing", "Identifiants du projet manquants", "h"})
	status, body, _ = r.do(t, "POST", "/requests/run-1%2Fcheck/answer", map[string]any{"answer": "A"})
	if p := problemOf(t, status, body, 502, "resume_failed"); p["refusal"] == nil {
		t.Errorf("refusal manquant : %s", body)
	}
	r.resumer.err = io.ErrUnexpectedEOF
	status, body, _ = r.do(t, "POST", "/requests/run-1%2Fcheck/resumption", nil)
	if p := problemOf(t, status, body, 502, "resume_failed"); p["refusal"] != nil {
		t.Errorf("un échec sans document de l'opérateur porte un refus : %s", body)
	}
}
