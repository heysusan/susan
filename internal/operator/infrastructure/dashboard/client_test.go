package dashboard_test

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"github.com/getkin/kin-openapi/openapi3"
	"github.com/getkin/kin-openapi/openapi3filter"
	"github.com/getkin/kin-openapi/routers"
	"github.com/getkin/kin-openapi/routers/legacy"

	"github.com/gplanchat/susan/internal/operator/application"
	"github.com/gplanchat/susan/internal/operator/domain"
	"github.com/gplanchat/susan/internal/operator/infrastructure/dashboard"
)

type call struct {
	method, path, auth string
	body               []byte
}

// contract is a server that answers like nexus-dashboard and checks every request against api/openapi.yaml: the path, the
// method, the body and the presence of the run token.
type contract struct {
	t      *testing.T
	mu     sync.Mutex
	calls  []call
	status int    // answer of the next requests; 0 means the success of the contract
	state  []byte // what GET state returns
	*httptest.Server
}

func newContract(t *testing.T) *contract {
	t.Helper()
	doc, err := openapi3.NewLoader().LoadFromFile("../../../../api/openapi.yaml")
	if err != nil {
		t.Fatal(err)
	}
	router, err := legacy.NewRouter(doc)
	if err != nil {
		t.Fatal(err)
	}
	c := &contract{t: t}
	c.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		r.Body = io.NopCloser(bytes.NewReader(body))
		route, params, err := router.FindRoute(r)
		if err != nil {
			t.Errorf("%s %s is not in the contract: %v", r.Method, r.URL.Path, err)
			w.WriteHeader(http.StatusNotFound)
			return
		}
		if err := validate(r, route, params); err != nil {
			t.Errorf("%s %s does not follow the contract: %v", r.Method, r.URL.Path, err)
		}
		c.mu.Lock()
		c.calls = append(c.calls, call{r.Method, r.URL.Path, r.Header.Get("Authorization"), body})
		status, state := c.status, c.state
		c.mu.Unlock()
		switch {
		case status != 0:
			w.WriteHeader(status)
		case r.Method == http.MethodGet:
			_, _ = w.Write(state)
		default:
			w.WriteHeader(http.StatusNoContent)
		}
	}))
	t.Cleanup(c.Close)
	return c
}

func (c *contract) last() call {
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.calls) == 0 {
		c.t.Fatal("the dashboard received nothing")
	}
	return c.calls[len(c.calls)-1]
}

func validate(r *http.Request, route *routers.Route, params map[string]string) error {
	return openapi3filter.ValidateRequest(r.Context(), &openapi3filter.RequestValidationInput{
		Request: r, PathParams: params, Route: route,
		Options: &openapi3filter.Options{AuthenticationFunc: func(_ context.Context, in *openapi3filter.AuthenticationInput) error {
			if in.RequestValidationInput.Request.Header.Get("Authorization") == "" {
				return errors.New("no token")
			}
			return nil
		}},
	})
}

// The contract server is only worth what it refuses: a body outside api/openapi.yaml, and a request without a token.
func TestTheContractRefusesABodyOutsideItAndARequestWithoutAToken(t *testing.T) {
	doc, err := openapi3.NewLoader().LoadFromFile("../../../../api/openapi.yaml")
	if err != nil {
		t.Fatal(err)
	}
	router, err := legacy.NewRouter(doc)
	if err != nil {
		t.Fatal(err)
	}
	for name, c := range map[string]struct{ body, token string }{
		"a request without its question":  {`{"run_id":"run-1","kind":"decision","resume_step":"use"}`, "Bearer x"},
		"a request of an unknown kind":    {`{"run_id":"run-1","kind":"whim","question":"?","resume_step":"use"}`, "Bearer x"},
		"a well-formed one without token": {`{"run_id":"run-1","kind":"decision","question":"?","resume_step":"use"}`, ""},
	} {
		r := httptest.NewRequest(http.MethodPost, "/api/runs/run-1/requests", bytes.NewReader([]byte(c.body)))
		r.Header.Set("Content-Type", "application/json")
		if c.token != "" {
			r.Header.Set("Authorization", c.token)
		}
		route, params, err := router.FindRoute(r)
		if err != nil {
			t.Fatal(err)
		}
		if validate(r, route, params) == nil {
			t.Errorf("%s passes the contract", name)
		}
	}
}

type tokens struct{}

func (tokens) Token(run domain.RunID) string { return "token-of-" + string(run) }

func client(c *contract) *dashboard.Client {
	return &dashboard.Client{URL: c.URL + "/api", Tokens: tokens{}}
}

func TestARequestIsDepositedInTheShapeOfTheContractWithTheTokenOfItsRun(t *testing.T) {
	c := newContract(t)

	err := client(c).Deposit(context.Background(), "p", "run-1", application.Request{
		QuestionID: "q1", Kind: "decision", Question: "A ou B ?", Options: []string{"A", "B"}, Recommended: "A", ResumeStep: "use",
	})

	if err != nil {
		t.Fatal(err)
	}
	got := c.last()
	if got.method != "POST" || got.path != "/api/runs/run-1/requests" || got.auth != "Bearer token-of-run-1" {
		t.Errorf("got %s %s with %q", got.method, got.path, got.auth)
	}
	for _, want := range []string{`"run_id":"run-1"`, `"question_id":"q1"`, `"resume_step":"use"`, `"recommended":"A"`} {
		if !bytes.Contains(got.body, []byte(want)) {
			t.Errorf("the body lacks %s: %s", want, got.body)
		}
	}
}

func TestAUsageReportIsSentInTheShapeOfTheContract(t *testing.T) {
	c := newContract(t)

	err := client(c).Report(context.Background(), "p", "run-1", application.UsageReport{
		Step: "red", Usage: application.Usage{Provider: "anthropic", Model: "haiku", Total: 1200, Input: 1000, Output: 200, BreakdownKnown: true},
	})

	if err != nil {
		t.Fatal(err)
	}
	got := c.last()
	if got.method != "POST" || got.path != "/api/runs/run-1/usage" {
		t.Errorf("got %s %s", got.method, got.path)
	}
	for _, want := range []string{`"step":"red"`, `"total_tokens":1200`, `"input_tokens":1000`, `"output_tokens":200`} {
		if !bytes.Contains(got.body, []byte(want)) {
			t.Errorf("the body lacks %s: %s", want, got.body)
		}
	}
}

func TestAUsageWithoutBreakdownSendsItsTotalOnly(t *testing.T) {
	c := newContract(t)

	if err := client(c).Report(context.Background(), "p", "run-1", application.UsageReport{Step: "red", Usage: application.Usage{Total: 300, Input: 7}}); err != nil {
		t.Fatal(err)
	}

	if got := c.last(); bytes.Contains(got.body, []byte("input_tokens")) || bytes.Contains(got.body, []byte("output_tokens")) {
		t.Errorf("a breakdown that is not known is sent: %s", got.body)
	}
}

func TestAStateFileGoesUpByteForByteAndComesBack(t *testing.T) {
	c := newContract(t)
	state := []byte(`{"WorkflowID":"exec-1","CurrentStep":"waiting"}`)

	if err := client(c).Put(context.Background(), "p", "run-1", application.StateFile{ExecutionID: "exec-1", Content: state, Valid: true}); err != nil {
		t.Fatal(err)
	}
	if got := c.last(); got.method != "PUT" || got.path != "/api/runs/run-1/state" || !bytes.Equal(got.body, state) {
		t.Errorf("got %s %s with %d bytes", got.method, got.path, len(got.body))
	}

	c.state = state
	back, err := client(c).Get(context.Background(), "p", "run-2")
	if err != nil || !bytes.Equal(back, state) {
		t.Errorf("got %q, %v", back, err)
	}
	if got := c.last(); got.method != "GET" || got.path != "/api/runs/run-2/state" || got.auth != "Bearer token-of-run-2" {
		t.Errorf("got %s %s with %q", got.method, got.path, got.auth)
	}
}

func TestAStateFileTheDashboardDoesNotKeepIsNotFound(t *testing.T) {
	c := newContract(t)
	c.status = http.StatusNotFound

	_, err := client(c).Get(context.Background(), "p", "run-2")

	var missing *application.StateFileNotFoundError
	if !errors.As(err, &missing) || missing.Run != "run-2" {
		t.Errorf("got %v, want a StateFileNotFoundError for the run", err)
	}
}

func TestARefusalOfTheDashboardIsAnErrorThatCarriesItsStatusAndNoBody(t *testing.T) {
	c := newContract(t)
	c.status = http.StatusInternalServerError

	err := client(c).Deposit(context.Background(), "p", "run-1", application.Request{Kind: "decision", Question: "?", ResumeStep: "use"})

	var refused *dashboard.RefusedError
	if !errors.As(err, &refused) || refused.Status != 500 || refused.Op != "deposit a request" {
		t.Fatalf("got %v, want a RefusedError with the status", err)
	}
}

func TestADashboardThatDoesNotAnswerIsAnErrorThatCarriesItsCause(t *testing.T) {
	c := newContract(t)
	target := client(c)
	c.Close()

	err := target.Report(context.Background(), "p", "run-1", application.UsageReport{Step: "red"})

	var unreachable *dashboard.UnreachableError
	if !errors.As(err, &unreachable) || unreachable.Unwrap() == nil {
		t.Fatalf("got %v, want an UnreachableError with its cause", err)
	}
}
