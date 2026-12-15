package httpapi_test

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gplanchat/susan/internal/projects/application"
	"github.com/gplanchat/susan/internal/projects/domain"
	"github.com/gplanchat/susan/internal/projects/infrastructure/memory"
	"github.com/gplanchat/susan/internal/projects/ui/httpapi"
)

// operatorRun is the 201 document of the fake operator, as the dashboard must hand it on.
const operatorRun = `{"id":"wr-1","project":"p1","workflow":"factory/ask","state":"queued"}`

// operator is a fake RunStarter: it records the specs it receives and the runs it cancels.
type operator struct {
	mu        sync.Mutex
	specs     []application.StartSpec
	cancelled []domain.RunID
	err       error
	cancelErr error
}

func (o *operator) Start(_ context.Context, spec application.StartSpec) (application.OperatorRun, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.specs = append(o.specs, spec)
	if o.err != nil {
		return application.OperatorRun{}, o.err
	}
	return application.OperatorRun{ID: "wr-1", Document: []byte(operatorRun)}, nil
}

func (o *operator) Cancel(_ context.Context, run domain.RunID) error {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.cancelled = append(o.cancelled, run)
	return o.cancelErr
}

// brokenLinks is a RunLinker whose Link always fails.
// brokenLinks fails Link and keeps the other methods of the links it wraps.
type brokenLinks struct{ application.RunLinks }

func (brokenLinks) Link(context.Context, domain.RunID, domain.ItemID, domain.RunID, domain.RunKind) error {
	return io.ErrClosedPipe
}

type clientToken string

func (c clientToken) Valid(token string) bool { return token != "" && token == string(c) }

var client = []string{"Authorization", "Bearer client-secret"}

type startRig struct {
	*rig
	op *operator
}

// newStartRig serves the handler on the in-memory stores, with a fake operator and a client token; a nil auth leaves
// ClientAuth unset.
func newStartRig(t *testing.T, auth interface{ Valid(string) bool }) *startRig {
	t.Helper()
	store, logs := memory.New(), &bytes.Buffer{}
	op := &operator{}
	svc := &application.Service{
		Items: store.Items(), Requests: store.Requests(), Confirmations: store.Confirmations(), IDs: &fixedIDs{},
		Facts:     application.CombineFacts{noFacts{}, application.ConfirmationFacts{Confirmations: store.Confirmations()}},
		Validator: validator{}, Resumer: &resumer{}, States: store.States(), Notifier: quiet{}, RunItems: store.Links(),
		Runs: op, Links: store.Links(),
		Settings: application.Settings{
			BaseURL: "https://factory.example", AgentTickets: 1,
			Delays: map[domain.RequestKind]time.Duration{domain.Decision: time.Hour, domain.Validation: 24 * time.Hour, domain.FailureTriage: time.Hour},
		},
		Now: func() time.Time { return now }, Log: slog.New(slog.DiscardHandler),
	}
	server := httpapi.NewServer(svc, tokens{}, &relay{}, slog.New(slog.NewJSONHandler(logs, nil)))
	if auth != nil {
		server.ClientAuth = auth
	}
	srv := httptest.NewServer(server.Handler())
	t.Cleanup(srv.Close)
	return &startRig{rig: &rig{svc: svc, srv: srv, store: store, logs: logs}, op: op}
}

func (r *startRig) seed(t *testing.T, project, change string) domain.ItemID {
	t.Helper()
	v, err := r.svc.CreateItem(context.Background(), application.NewItem{Type: domain.Task, Title: "t", Priority: domain.P1, Project: project, Change: change},
		domain.Creator{Kind: domain.Human, Name: "dashboard"})
	if err != nil {
		t.Fatal(err)
	}
	return v.Item.ID()
}

func (r *startRig) items(t *testing.T) int {
	t.Helper()
	all, err := r.store.Items().All(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return len(all)
}

func (r *startRig) started() int {
	r.op.mu.Lock()
	defer r.op.mu.Unlock()
	return len(r.op.specs)
}

func decode(t *testing.T, body []byte) map[string]any {
	t.Helper()
	var out map[string]any
	if err := json.Unmarshal(body, &out); err != nil {
		t.Fatalf("le corps n'est pas du JSON : %v : %s", err, body)
	}
	return out
}

// Spec project-items « Item créé » : la réponse porte le run de l'opérateur tel quel, l'item créé, et l'opérateur reçoit le
// projet, le workflow et les entrées de la commande.
func TestARunOrderAnswersTheRunOfTheOperatorAndTheItemCreatedForIt(t *testing.T) {
	r := newStartRig(t, clientToken("client-secret"))
	inputs := map[string]string{"change": "susan-cli", "a": "1"}

	status, body, _ := r.do(t, "POST", "/runs", map[string]any{"project": "p1", "workflow": "factory/ask", "inputs": inputs, "requester": "alice"}, client...)

	if status != 201 {
		t.Fatalf("POST /runs : %d %s", status, body)
	}
	got := decode(t, body)
	var want any
	_ = json.Unmarshal([]byte(operatorRun), &want)
	if !reflect.DeepEqual(got["run"], want) {
		t.Errorf("run = %v, attendu le document de l'opérateur %v", got["run"], want)
	}
	if got["item"] != "item-1" || got["itemCreated"] != true {
		t.Errorf("item = %v itemCreated = %v", got["item"], got["itemCreated"])
	}
	if len(r.op.specs) != 1 || r.op.specs[0].Project != "p1" || r.op.specs[0].Workflow != "factory/ask" || !reflect.DeepEqual(r.op.specs[0].Inputs, inputs) {
		t.Errorf("StartSpec reçu = %+v", r.op.specs)
	}
	assertMatches(t, "/components/schemas/RunStart", body)
}

// Spec project-items « Item donné ».
func TestARunOrderForAGivenItemAnswersThatItemNotCreated(t *testing.T) {
	r := newStartRig(t, clientToken("client-secret"))
	id := r.seed(t, "p1", "")

	status, body, _ := r.do(t, "POST", "/runs", map[string]any{"project": "p1", "workflow": "w", "item": string(id)}, client...)

	if status != 201 {
		t.Fatalf("POST /runs : %d %s", status, body)
	}
	got := decode(t, body)
	if got["item"] != string(id) || got["itemCreated"] != false {
		t.Errorf("item = %v itemCreated = %v", got["item"], got["itemCreated"])
	}
	if n := r.items(t); n != 1 {
		t.Errorf("%d items, attendu 1", n)
	}
}

// Spec project-items « Contrat de POST /runs ».
func TestARunOrderWithoutBodyProjectOrWorkflowIsAnInvalidRequest(t *testing.T) {
	for name, body := range map[string]any{
		"sans corps":    nil,
		"sans project":  map[string]any{"workflow": "w"},
		"sans workflow": map[string]any{"project": "p1"},
		"project vide":  map[string]any{"project": "", "workflow": "w"},
		"workflow vide": map[string]any{"project": "p1", "workflow": ""},
	} {
		t.Run(name, func(t *testing.T) {
			r := newStartRig(t, clientToken("client-secret"))
			status, out, _ := r.do(t, "POST", "/runs", body, client...)
			problemOf(t, status, out, 400, "invalid_request")
			if r.items(t) != 0 || r.started() != 0 {
				t.Errorf("%d items créés, %d runs demandés", r.items(t), r.started())
			}
		})
	}
}

// Spec dashboard-api « Jeton absent ».
func TestARunOrderWithoutTheClientTokenIsUnauthorized(t *testing.T) {
	for name, c := range map[string]struct {
		auth    interface{ Valid(string) bool }
		headers []string
	}{
		"sans en-tête":         {clientToken("client-secret"), nil},
		"jeton faux":           {clientToken("client-secret"), []string{"Authorization", "Bearer other"}},
		"jeton d'un run":       {clientToken("client-secret"), []string{"Authorization", "Bearer secret-token"}},
		"ClientAuth non réglé": {nil, client},
	} {
		t.Run(name, func(t *testing.T) {
			r := newStartRig(t, c.auth)
			status, body, _ := r.do(t, "POST", "/runs", map[string]any{"project": "p1", "workflow": "w"}, c.headers...)
			p := problemOf(t, status, body, 401, "unauthorized")
			if p["title"] != httpapi.ClientTokenTitle {
				t.Errorf("title = %v, attendu %q", p["title"], httpapi.ClientTokenTitle)
			}
			if r.started() != 0 || r.items(t) != 0 {
				t.Errorf("%d runs demandés, %d items créés", r.started(), r.items(t))
			}
		})
	}
}

// Spec project-items « Item inconnu ».
func TestARunOrderForAnUnknownItemIsNotFound(t *testing.T) {
	r := newStartRig(t, clientToken("client-secret"))

	status, body, _ := r.do(t, "POST", "/runs", map[string]any{"project": "p1", "workflow": "w", "item": "item-x"}, client...)

	problemOf(t, status, body, 404, "item_not_found")
	if r.started() != 0 {
		t.Errorf("%d runs demandés", r.started())
	}
}

// Spec project-items « Item d'un autre projet ».
func TestARunOrderForAnItemOfAnotherProjectIsAMismatch(t *testing.T) {
	r := newStartRig(t, clientToken("client-secret"))
	id := r.seed(t, "p1", "")

	status, body, _ := r.do(t, "POST", "/runs", map[string]any{"project": "p2", "workflow": "w", "item": string(id)}, client...)

	problemOf(t, status, body, 409, "item_mismatch")
	if r.started() != 0 {
		t.Errorf("%d runs demandés", r.started())
	}
}

// Spec project-items « Plusieurs items ».
func TestARunOrderMatchingSeveralItemsIsAmbiguousAndListsThem(t *testing.T) {
	r := newStartRig(t, clientToken("client-secret"))
	a, b := r.seed(t, "p1", "susan-cli"), r.seed(t, "p1", "susan-cli")

	status, body, _ := r.do(t, "POST", "/runs", map[string]any{"project": "p1", "workflow": "w", "inputs": map[string]string{"change": "susan-cli"}}, client...)

	p := problemOf(t, status, body, 409, "item_ambiguous")
	if want := []any{string(a), string(b)}; !reflect.DeepEqual(p["items"], want) {
		t.Errorf("items = %v, attendu %v", p["items"], want)
	}
	if r.started() != 0 {
		t.Errorf("%d runs demandés", r.started())
	}
}

// Spec project-items « Projet inconnu ».
func TestARunOrderRefusedByTheOperatorIsNotStartedAndCreatesNoItem(t *testing.T) {
	r := newStartRig(t, clientToken("client-secret"))
	r.op.err = &refused{"project_unknown", "Projet inconnu", "Déclarez le projet inconnu auprès de l'opérateur."}

	status, body, _ := r.do(t, "POST", "/runs", map[string]any{"project": "inconnu", "workflow": "w", "inputs": map[string]string{"change": "susan-cli"}}, client...)

	p := problemOf(t, status, body, 502, "run_not_started")
	if refusal, _ := p["refusal"].(map[string]any); refusal["code"] != "project_unknown" {
		t.Errorf("refusal = %v", p["refusal"])
	}
	if n := r.items(t); n != 0 {
		t.Errorf("%d items créés", n)
	}
}

// Spec project-items « Rattachement en échec » : le run est annulé, même quand l'annulation échoue, et le problème porte
// son identifiant.
func TestARunThatCannotBeLinkedIsCancelledAndTheProblemNamesIt(t *testing.T) {
	r := newStartRig(t, clientToken("client-secret"))
	r.svc.Links = brokenLinks{r.svc.Links}
	r.op.cancelErr = io.ErrUnexpectedEOF

	status, body, _ := r.do(t, "POST", "/runs", map[string]any{"project": "p1", "workflow": "w", "inputs": map[string]string{"change": "susan-cli"}}, client...)

	p := problemOf(t, status, body, 502, "run_not_started")
	if p["run"] != "wr-1" {
		t.Errorf("run = %v, attendu wr-1 : %s", p["run"], body)
	}
	if !reflect.DeepEqual(r.op.cancelled, []domain.RunID{"wr-1"}) {
		t.Errorf("runs annulés = %v", r.op.cancelled)
	}
}

// Spec dashboard-api « Run démarré ».
func TestAStartedRunIsLoggedWithoutTheValuesOfItsInputs(t *testing.T) {
	r := newStartRig(t, clientToken("client-secret"))

	status, body, _ := r.do(t, "POST", "/runs", map[string]any{
		"project": "p1", "workflow": "factory/ask", "requester": "alice", "inputs": map[string]string{"api_key": "s3cr3t"},
	}, client...)

	if status != 201 {
		t.Fatalf("POST /runs : %d %s", status, body)
	}
	logs := r.logs.String()
	for _, want := range []string{"wr-1", "item-1", "p1", "factory/ask", "127.0.0.1", "alice"} {
		if !strings.Contains(logs, want) {
			t.Errorf("le journal ne porte pas %q : %s", want, logs)
		}
	}
	if strings.Contains(logs, "s3cr3t") {
		t.Errorf("le journal porte la valeur d'une entrée : %s", logs)
	}
}

// Spec dashboard-api « Adresse posée par le client ».
func TestTheLogKeepsTheConnectionAddressNotTheForwardedOne(t *testing.T) {
	r := newStartRig(t, clientToken("client-secret"))

	status, body, _ := r.do(t, "POST", "/runs", map[string]any{"project": "p1", "workflow": "w"}, append([]string{"X-Forwarded-For", "203.0.113.9"}, client...)...)

	if status != 201 {
		t.Fatalf("POST /runs : %d %s", status, body)
	}
	logs := r.logs.String()
	if !strings.Contains(logs, "127.0.0.1") || strings.Contains(logs, "203.0.113.9") {
		t.Errorf("le journal doit porter l'adresse de la connexion et non X-Forwarded-For : %s", logs)
	}
}

// Scenarios: Untyped idea drafted, Typed idea drafted (dashboard-api « Drafting launch with an untyped change name »).
func TestUntypedChangeNameIsRefusedWith422(t *testing.T) {
	for _, route := range []string{"POST /items/{id}/runs", "POST /runs"} {
		launch := func(t *testing.T, change string) (*startRig, int, []byte) {
			t.Helper()
			r := newStartRig(t, clientToken("client-secret"))
			id := r.seed(t, "p1", change)
			body := map[string]any{"project": "p1", "workflow": "openspec-tdd/flow-propose", "inputs": map[string]string{"change": change}}
			path := "/items/" + string(id) + "/runs"
			if route == "POST /runs" {
				body["item"], path = string(id), "/runs"
			}
			status, out, _ := r.do(t, "POST", path, body, client...)
			return r, status, out
		}

		t.Run(route+": an untyped idea drafted answers 422 change_name_untyped and starts no run", func(t *testing.T) {
			r, status, out := launch(t, "export-csv")
			p := problemOf(t, status, out, 422, "change_name_untyped")
			if detail, _ := p["detail"].(string); !strings.Contains(detail, "feat-") {
				t.Errorf("detail %q does not name the prefix feat-", detail)
			}
			if n := r.started(); n != 0 {
				t.Errorf("the run starter received %d runs, want 0", n)
			}
		})

		t.Run(route+": a typed idea drafted starts its run", func(t *testing.T) {
			r, status, out := launch(t, "feat-export-csv")
			if status != 201 {
				t.Fatalf("%s: %d %s, want 201", route, status, out)
			}
			if n := r.started(); n != 1 {
				t.Errorf("the run starter received %d runs, want 1", n)
			}
		})
	}
}
