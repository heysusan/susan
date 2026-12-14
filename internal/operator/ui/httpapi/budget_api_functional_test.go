package httpapi_test

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/getkin/kin-openapi/openapi3"

	"github.com/gplanchat/susan/internal/operator/application"
	"github.com/gplanchat/susan/internal/operator/domain"
	"github.com/gplanchat/susan/internal/operator/ui/httpapi"
)

// --- memory adapters of the budget ports ---

// memBudgets is a memory BudgetStore: it keeps snapshots, so that a caller never shares a budget with the store.
type memBudgets struct {
	mu    sync.Mutex
	saved map[domain.ProjectID]domain.BudgetSnapshot
}

var _ application.BudgetStore = (*memBudgets)(nil)

func (m *memBudgets) Get(_ context.Context, project domain.ProjectID) (*domain.Budget, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	s, ok := m.saved[project]
	if !ok {
		return domain.NewBudget(project), nil
	}
	return domain.RestoreBudget(s)
}

func (m *memBudgets) Save(_ context.Context, b *domain.Budget) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.saved[b.Project()] = b.Snapshot()
	return nil
}

func (m *memBudgets) All(context.Context) ([]*domain.Budget, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	projects := make([]domain.ProjectID, 0, len(m.saved))
	for p := range m.saved {
		projects = append(projects, p)
	}
	sort.Slice(projects, func(i, j int) bool { return projects[i] < projects[j] })
	out := make([]*domain.Budget, 0, len(projects))
	for _, p := range projects {
		b, err := domain.RestoreBudget(m.saved[p])
		if err != nil {
			return nil, err
		}
		out = append(out, b)
	}
	return out, nil
}

// fakeSpending gives a set spend, or a set error, per project.
type fakeSpending struct {
	mu     sync.Mutex
	spends map[domain.ProjectID]domain.Spend
	fails  map[domain.ProjectID]error
}

var _ application.Spending = (*fakeSpending)(nil)

func (f *fakeSpending) MonthSpend(_ context.Context, project domain.ProjectID, _ domain.Month, _ time.Time) (domain.Spend, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.fails[project]; err != nil {
		return domain.Spend{}, err
	}
	return f.spends[project], nil
}

// usageStoreDownError stands for a consumption store that cannot be read.
type usageStoreDownError struct{}

func (*usageStoreDownError) Error() string { return "The consumption store cannot be read." }

// idleExecutor starts nothing: the runs of these tests are cancelled or read, never started.
type idleExecutor struct{}

func (idleExecutor) Start(context.Context, application.StartSpec) error            { return nil }
func (idleExecutor) Stop(context.Context, domain.RunID) error                      { return nil }
func (idleExecutor) CatchUp(context.Context, domain.ProjectID, domain.RunID) error { return nil }
func (idleExecutor) Discard(context.Context, domain.ProjectID, domain.RunID) error { return nil }
func (idleExecutor) Journals(context.Context) ([]application.Journal, error)       { return nil, nil }

// --- the rig: the real operator, on memory adapters, behind the real handler ---

type budgetRig struct {
	t        *testing.T
	h        http.Handler
	runs     *memRuns
	budgets  *memBudgets
	spending *fakeSpending
}

func newBudgetRig(t *testing.T) *budgetRig {
	t.Helper()
	r := &budgetRig{
		t: t, runs: &memRuns{}, budgets: &memBudgets{saved: map[domain.ProjectID]domain.BudgetSnapshot{}},
		spending: &fakeSpending{spends: map[domain.ProjectID]domain.Spend{}, fails: map[domain.ProjectID]error{}},
	}
	op := application.New(application.Config{
		Limits: domain.Limits{Global: 2, DefaultPerProject: 2}, Logger: slog.New(slog.DiscardHandler),
	}, application.Deps{
		Runs: r.runs, Executor: idleExecutor{}, Projects: knownProjects{"acme": true, "beta": true}, Vault: &countingVault{}, Stacks: &countingStacks{},
		Usage: noUsage{}, IDs: &countingIDs{}, Budgets: r.budgets, Spending: r.spending, Clock: func() time.Time { return t0 },
	})
	r.h = httpapi.NewHandler(op, httpapi.BearerToken(token), httpapi.Options{Clock: func() time.Time { return t0 }})
	return r
}

// capped stores the monthly caps of a project, as a person set them before the test.
func (r *budgetRig) capped(project domain.ProjectID, caps domain.Caps) {
	r.t.Helper()
	b := domain.NewBudget(project)
	must(r.t, b.SetMonthly(caps, "local", t0.Add(-time.Hour)))
	must(r.t, r.budgets.Save(context.Background(), b))
}

// send sends an authorized request and checks the response against the contract of api/operator/openapi.yaml, path
// being the template of the route.
func (r *budgetRig) send(method, target, path, body string) *httptest.ResponseRecorder {
	r.t.Helper()
	req := httptest.NewRequest(method, target, strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+token)
	rec := httptest.NewRecorder()
	r.h.ServeHTTP(rec, req)
	conformsToTheRoute(r.t, method, path, rec)
	return rec
}

func (r *budgetRig) submit(project string) *httptest.ResponseRecorder {
	r.t.Helper()
	body := `{"project":"` + project + `","workflow":"factory/apply-change","inputs":{}}`
	return r.send("POST", "/v1/runs", "/v1/runs", body)
}

// conformsToTheRoute checks the body against the schema of the response the route declares for the status.
func conformsToTheRoute(t *testing.T, method, path string, rec *httptest.ResponseRecorder) {
	t.Helper()
	data, err := os.ReadFile(specPath)
	must(t, err)
	doc, err := openapi3.NewLoader().LoadFromData(data)
	must(t, err)
	item := doc.Paths.Find(path)
	if item == nil || item.GetOperation(method) == nil {
		t.Errorf("the specification has no route %s %s", method, path)
		return
	}
	ref := item.GetOperation(method).Responses.Status(rec.Code)
	if ref == nil || ref.Value == nil {
		t.Errorf("the specification declares no response %d for %s %s", rec.Code, method, path)
		return
	}
	media := ref.Value.Content.Get("application/json")
	if media == nil || media.Schema == nil {
		t.Errorf("the response %d of %s %s has no JSON schema", rec.Code, method, path)
		return
	}
	var value any
	if err := json.Unmarshal(rec.Body.Bytes(), &value); err != nil {
		t.Errorf("the body is not JSON: %v\n%s", err, rec.Body)
		return
	}
	if err := media.Schema.Value.VisitJSON(value); err != nil {
		t.Errorf("the response %d of %s %s does not match the contract: %v\n%s", rec.Code, method, path, err, rec.Body)
	}
}

func tokensCap(n uint64) *uint64 { return &n }

func eurosCap(m domain.Micros) *domain.Micros { return &m }

func object(t *testing.T, v any, name string) map[string]any {
	t.Helper()
	m, ok := v.(map[string]any)
	if !ok {
		t.Fatalf("%s is not an object: %v", name, v)
	}
	return m
}

// expectError checks the status, the code, and the title and hint when given.
func expectError(t *testing.T, rec *httptest.ResponseRecorder, status int, code, title, hint string) {
	t.Helper()
	if rec.Code != status {
		t.Errorf("status = %d, want %d: %s", rec.Code, status, rec.Body)
	}
	e := errorOf(t, rec)
	if e["code"] != code {
		t.Errorf("code = %v, want %s", e["code"], code)
	}
	if title != "" && e["title"] != title {
		t.Errorf("title = %q\nwant    %q", e["title"], title)
	}
	if hint != "" && e["hint"] != hint {
		t.Errorf("hint = %q\nwant   %q", e["hint"], hint)
	}
}

const (
	budgetPath        = "/v1/projects/{name}/budget"
	unreadableTitle   = "La dépense du projet « acme » ne peut pas être lue"
	unreadableHint    = "Aucune nouvelle exécution du projet ne démarre tant que sa dépense reste illisible ; les exécutions en cours continuent. Réessayez dans une minute ; si l'erreur persiste, vérifiez le stockage de la consommation de l'opérateur."
	unpricedHint      = "Ce mois-ci, le projet a consommé 40 000 jetons d'un modèle absent de la table des prix ; leur coût en euros est inconnu. Aucune nouvelle exécution ne démarre tant que le plafond en euros reste fixé. Retirez ce plafond sur la page Budget du projet, ou mettez l'opérateur à jour vers une version dont la table des prix contient ce modèle."
	exhaustedTitle    = "Le plafond du mois du projet « acme » est atteint"
	eurosExhausted    = "Le projet a dépensé 52,00 € pour un plafond de 50,00 € ; aucune nouvelle exécution ne démarre. Relevez le plafond mensuel sur la page Budget du projet : /budget?project=acme."
	tokensExhausted   = "Le projet a dépensé 1 200 000 jetons pour un plafond de 1 000 000 jetons ; aucune nouvelle exécution ne démarre. Relevez le plafond mensuel sur la page Budget du projet : /budget?project=acme."
	budgetMonthEnd    = "2026-10-31T23:59:59Z"
	budgetChangedAt   = "2026-10-14T09:00:00Z"
	budgetCancelledID = "wr-budget"
)

// Scenarios « Reading a budget », « Change recorded » (the author of the body is recorded).
func TestBudgetAPIReadAndChange(t *testing.T) {
	r := newBudgetRig(t)
	r.spending.spends["acme"] = domain.Spend{Tokens: 800_000, Model: 40_000_000}
	stopped, err := domain.Request(budgetCancelledID, "acme", "factory/apply-change", nil, t0.Add(-time.Hour))
	must(t, err)
	_, err = stopped.Cancel(t0.Add(-time.Minute), domain.CancelBudget)
	must(t, err)
	r.runs.runs = append(r.runs.runs, stopped)

	put := r.send("PUT", "/v1/projects/acme/budget", budgetPath, `{"tokens":1000000,"euros_micros":50000000,"author":"local"}`)
	if put.Code != http.StatusOK {
		t.Fatalf("PUT status = %d: %s", put.Code, put.Body)
	}
	if got := decode(t, put); got["project"] != "acme" {
		t.Errorf("PUT project = %v, want acme", got["project"])
	}

	get := r.send("GET", "/v1/projects/acme/budget", budgetPath, "")
	if get.Code != http.StatusOK {
		t.Fatalf("GET status = %d: %s", get.Code, get.Body)
	}
	got := decode(t, get)
	if got["project"] != "acme" || got["month_end"] != budgetMonthEnd {
		t.Errorf("project = %v, month_end = %v, want acme and %s", got["project"], got["month_end"], budgetMonthEnd)
	}
	for name, want := range map[string][4]float64{"tokens": {800_000, 1_000_000, 200_000, 80}, "euros": {40_000_000, 50_000_000, 10_000_000, 80}} {
		c := object(t, got[name], name)
		if c["spent"] != want[0] || c["cap"] != want[1] || c["remaining"] != want[2] || c["share"] != want[3] || c["state"] != "warning" {
			t.Errorf("%s = %v, want spent %v, cap %v, remaining %v, share %v, state warning", name, c, want[0], want[1], want[2], want[3])
		}
	}
	if cancelled, _ := got["cancelled_runs"].([]any); len(cancelled) != 1 || cancelled[0] != budgetCancelledID {
		t.Errorf("cancelled_runs = %v, want [%s]", got["cancelled_runs"], budgetCancelledID)
	}
	history, _ := got["history"].([]any)
	if len(history) != 2 {
		t.Fatalf("history = %v, want the two changes of the PUT", got["history"])
	}
	kinds := map[any]any{}
	for i, entry := range history {
		e := object(t, entry, "history entry")
		if e["author"] != "local" || e["at"] != budgetChangedAt || e["old"] != nil {
			t.Errorf("history[%d] = %v, want author local, at %s, old null", i, e, budgetChangedAt)
		}
		kinds[e["kind"]] = e["new"]
	}
	if kinds["tokens"] != float64(1_000_000) || kinds["euros"] != float64(50_000_000) {
		t.Errorf("history = %v, want tokens set to 1000000 and euros to 50000000", history)
	}

	// Unsetting the token cap: the reading shows it unset, and the history records it first.
	put = r.send("PUT", "/v1/projects/acme/budget", budgetPath, `{"tokens":null,"euros_micros":50000000,"author":"local"}`)
	if put.Code != http.StatusOK {
		t.Fatalf("second PUT status = %d: %s", put.Code, put.Body)
	}
	got = decode(t, put)
	if c := object(t, got["tokens"], "tokens"); c["cap"] != nil || c["state"] != "unset" {
		t.Errorf("tokens = %v, want cap null and state unset", c)
	}
	history, _ = got["history"].([]any)
	if len(history) != 3 {
		t.Fatalf("history = %v, want three changes", got["history"])
	}
	if e := object(t, history[0], "history[0]"); e["kind"] != "tokens" || e["old"] != float64(1_000_000) || e["new"] != nil {
		t.Errorf("history[0] = %v, want tokens from 1000000 to null", e)
	}
}

// Scenario « Cap of zero », with each error code of the budget routes and its status.
func TestBudgetAPIErrors(t *testing.T) {
	t.Run("a change of the caps of a project the operator does not serve is project_unknown", func(t *testing.T) {
		r := newBudgetRig(t)
		rec := r.send("PUT", "/v1/projects/ghost/budget", budgetPath, `{"tokens":1000,"euros_micros":null,"author":"local"}`)
		expectError(t, rec, http.StatusNotFound, "project_unknown", "", "")
	})
	t.Run("a cap of zero is budget_invalid and changes nothing", func(t *testing.T) {
		r := newBudgetRig(t)
		r.capped("acme", domain.Caps{Euros: eurosCap(50_000_000)})
		rec := r.send("PUT", "/v1/projects/acme/budget", budgetPath, `{"tokens":null,"euros_micros":0,"author":"local"}`)
		expectError(t, rec, http.StatusUnprocessableEntity, "budget_invalid",
			"Un plafond doit être supérieur à zéro", "Saisissez un montant supérieur à zéro, ou videz le champ pour retirer le plafond.")
		get := r.send("GET", "/v1/projects/acme/budget", budgetPath, "")
		if c, _ := decode(t, get)["euros"].(map[string]any); c["cap"] != float64(50_000_000) {
			t.Errorf("euros = %v, want the cap of 50000000 kept", c)
		}
	})
	t.Run("a spend that cannot be read is budget_unreadable", func(t *testing.T) {
		r := newBudgetRig(t)
		r.capped("acme", domain.Caps{Euros: eurosCap(50_000_000)})
		r.spending.fails["acme"] = &usageStoreDownError{}
		rec := r.send("GET", "/v1/projects/acme/budget", budgetPath, "")
		expectError(t, rec, http.StatusServiceUnavailable, "budget_unreadable", unreadableTitle, unreadableHint)
	})
	t.Run("a body that is not the expected document is input_invalid", func(t *testing.T) {
		r := newBudgetRig(t)
		rec := r.send("PUT", "/v1/projects/acme/budget", budgetPath, `{"tokens":"many"}`)
		expectError(t, rec, http.StatusBadRequest, "input_invalid", "", "")
	})
	t.Run("a request without the token is unauthorized", func(t *testing.T) {
		r := newBudgetRig(t)
		for _, target := range []string{"/v1/budgets", "/v1/projects/acme/budget"} {
			rec := httptest.NewRecorder()
			r.h.ServeHTTP(rec, httptest.NewRequest("GET", target, nil))
			path := budgetPath
			if target == "/v1/budgets" {
				path = target
			}
			conformsToTheRoute(t, "GET", path, rec)
			expectError(t, rec, http.StatusUnauthorized, "unauthorized", "", "")
		}
	})
}

// Scenarios « List with an unreadable project », « One unreadable project among several ».
func TestBudgetAPIListWithAnUnreadableProject(t *testing.T) {
	r := newBudgetRig(t)
	r.capped("acme", domain.Caps{Euros: eurosCap(50_000_000)})
	r.capped("beta", domain.Caps{Tokens: tokensCap(1_000_000)})
	r.spending.fails["acme"] = &usageStoreDownError{}
	r.spending.spends["beta"] = domain.Spend{Tokens: 300_000}

	rec := r.send("GET", "/v1/budgets", "/v1/budgets", "")

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body)
	}
	list, _ := decode(t, rec)["budgets"].([]any)
	if len(list) != 2 {
		t.Fatalf("budgets = %s, want two entries", rec.Body)
	}
	entries := map[any]map[string]any{}
	for _, v := range list {
		e := object(t, v, "entry")
		entries[e["project"]] = e
	}
	acme, beta := entries["acme"], entries["beta"]
	if acme == nil || beta == nil {
		t.Fatalf("budgets = %s, want the entries of acme and beta", rec.Body)
	}
	if _, has := acme["reading"]; has {
		t.Errorf("acme = %v, want no reading", acme)
	}
	e := object(t, acme["error"], "error of acme")
	if e["code"] != "budget_unreadable" || e["title"] != unreadableTitle || e["hint"] != unreadableHint {
		t.Errorf("error of acme = %v, want budget_unreadable with its title and hint", e)
	}
	if _, has := beta["error"]; has {
		t.Errorf("beta = %v, want no error", beta)
	}
	reading := object(t, beta["reading"], "reading of beta")
	if c := object(t, reading["tokens"], "tokens of beta"); c["spent"] != float64(300_000) || c["cap"] != float64(1_000_000) || c["state"] != "ok" {
		t.Errorf("tokens of beta = %v, want 300000 spent of 1000000, ok", c)
	}
}

// Scenario « Request from susan », in euros and in tokens.
func TestBudgetAPISubmitOverTheCap(t *testing.T) {
	cases := []struct {
		name  string
		caps  domain.Caps
		spend domain.Spend
		hint  string
	}{
		{"a spend of 52 euros on a cap of 50 euros", domain.Caps{Euros: eurosCap(50_000_000)}, domain.Spend{Model: 52_000_000}, eurosExhausted},
		{"a spend of 1 200 000 tokens on a cap of 1 000 000 tokens", domain.Caps{Tokens: tokensCap(1_000_000)}, domain.Spend{Tokens: 1_200_000}, tokensExhausted},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			r := newBudgetRig(t)
			r.capped("acme", c.caps)
			r.spending.spends["acme"] = c.spend

			rec := r.submit("acme")

			expectError(t, rec, http.StatusConflict, "budget_exhausted", exhaustedTitle, c.hint)
			if len(r.runs.runs) != 0 {
				t.Errorf("runs = %d, want no run created", len(r.runs.runs))
			}
		})
	}
}

// Scenarios « Usage store down », « Unpriced model under a euro cap ».
func TestBudgetAPISubmitWhenSpendIsUnreadable(t *testing.T) {
	t.Run("the consumption store fails", func(t *testing.T) {
		r := newBudgetRig(t)
		r.capped("acme", domain.Caps{Euros: eurosCap(50_000_000)})
		r.spending.fails["acme"] = &usageStoreDownError{}

		rec := r.submit("acme")

		expectError(t, rec, http.StatusServiceUnavailable, "budget_unreadable", unreadableTitle, unreadableHint)
		if len(r.runs.runs) != 0 {
			t.Errorf("runs = %d, want no run created", len(r.runs.runs))
		}
	})
	t.Run("an unpriced model under a euro cap", func(t *testing.T) {
		r := newBudgetRig(t)
		r.capped("acme", domain.Caps{Euros: eurosCap(50_000_000)})
		r.spending.spends["acme"] = domain.Spend{Tokens: 140_000, Model: 20_000_000, Unpriced: 40_000}

		rec := r.submit("acme")

		expectError(t, rec, http.StatusServiceUnavailable, "budget_unreadable", unreadableTitle, unpricedHint)
		if len(r.runs.runs) != 0 {
			t.Errorf("runs = %d, want no run created", len(r.runs.runs))
		}
	})
}

func cancellationOf(t *testing.T, rec *httptest.ResponseRecorder) (map[string]any, bool) {
	t.Helper()
	v, present := decode(t, rec)["cancellation"]
	if !present {
		return nil, false
	}
	return object(t, v, "cancellation"), true
}

// Scenarios « Cancellation by a client », « Run never cancelled ».
func TestCancellationCauseExposed(t *testing.T) {
	r := newBudgetRig(t)
	cancelled, err := domain.Request("wr-cancel", "acme", "factory/apply-change", nil, t0)
	must(t, err)
	done, err := domain.Request("wr-done", "acme", "factory/apply-change", nil, t0)
	must(t, err)
	must(t, done.Admit(at(5)))
	must(t, done.Hello(at(70)))
	must(t, done.Finish(domain.Outcome{ExitCode: 0}, at(600)))
	r.runs.runs = append(r.runs.runs, cancelled, done)

	rec := r.send("POST", "/v1/runs/wr-cancel/cancel", "/v1/runs/{id}/cancel", "")

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body)
	}
	if c, ok := cancellationOf(t, rec); !ok || c["cause"] != "requested" {
		t.Errorf("cancellation = %v, want the cause requested: %s", c, rec.Body)
	}
	get := r.send("GET", "/v1/runs/wr-cancel", "/v1/runs/{id}", "")
	if c, ok := cancellationOf(t, get); !ok || c["cause"] != "requested" {
		t.Errorf("cancellation read again = %v, want the cause requested: %s", c, get.Body)
	}
	// A run never cancelled: no cancellation at all.
	completed := r.send("GET", "/v1/runs/wr-done", "/v1/runs/{id}", "")
	if completed.Code != http.StatusOK || decode(t, completed)["state"] != "completed" {
		t.Fatalf("status = %d, want a completed run: %s", completed.Code, completed.Body)
	}
	if c, ok := cancellationOf(t, completed); ok {
		t.Errorf("cancellation of the completed run = %v, want none", c)
	}
}

// Scenario « Cause sent by a client ».
func TestCancellationCannotBeSetByAClient(t *testing.T) {
	r := newBudgetRig(t)
	run, err := domain.Request("wr-cause", "acme", "factory/apply-change", nil, t0)
	must(t, err)
	r.runs.runs = append(r.runs.runs, run)

	rec := r.send("POST", "/v1/runs/wr-cause/cancel", "/v1/runs/{id}/cancel", `{"cause":"budget"}`)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body)
	}
	if c, ok := cancellationOf(t, rec); !ok || c["cause"] != "requested" {
		t.Errorf("cancellation = %v, want the cause requested: %s", c, rec.Body)
	}
	if got := run.CancelCause(); got != domain.CancelRequested {
		t.Errorf("recorded cause = %q, want requested", got)
	}
}
