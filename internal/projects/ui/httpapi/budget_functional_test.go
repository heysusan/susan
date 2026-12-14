package httpapi_test

import (
	"context"
	"testing"
	"time"

	"github.com/gplanchat/susan/internal/projects/application"
)

// fakeBudgets stands for the operator client on the Budgets port: a set list, a set reading per project and a set error
// per method. SetCaps records the update and the author it receives.
type fakeBudgets struct {
	entries  []application.BudgetEntry
	readings map[string]application.BudgetReading
	listErr  error
	getErr   error
	setErr   error
	authors  []string
	updates  []application.CapsUpdate
}

func (f *fakeBudgets) List(context.Context) ([]application.BudgetEntry, error) {
	return f.entries, f.listErr
}

func (f *fakeBudgets) Get(_ context.Context, project string) (application.BudgetReading, error) {
	if f.getErr != nil {
		return application.BudgetReading{}, f.getErr
	}
	return f.readings[project], nil
}

func (f *fakeBudgets) SetCaps(_ context.Context, project string, u application.CapsUpdate, author string) (application.BudgetReading, error) {
	f.authors = append(f.authors, author)
	f.updates = append(f.updates, u)
	if f.setErr != nil {
		return application.BudgetReading{}, f.setErr
	}
	r := f.readings[project]
	r.Tokens.Cap, r.Euros.Cap = u.Tokens, u.EurosMicros
	return r, nil
}

// statusRefused is the refusal of the operator, refused of server_test.go, with the HTTP status the operator answered.
// ponytail: wraps refused instead of adding a field to it, so the positional literals of the other tests stay as they are.
type statusRefused struct {
	*refused
	status int
}

func (r *statusRefused) Status() int { return r.status }

func refusedWith(status int, code, title, hint string) error {
	return &statusRefused{refused: &refused{code, title, hint}, status: status}
}

func ptr(v uint64) *uint64 { return &v }

func acmeReading() application.BudgetReading {
	return application.BudgetReading{
		Project:       "acme",
		MonthEnd:      time.Date(2026, 11, 30, 23, 59, 59, 0, time.UTC),
		Tokens:        application.CapReading{Spent: 800_000, Cap: ptr(1_000_000), Remaining: 200_000, Share: 80, State: "warning"},
		Euros:         application.CapReading{Spent: 12_000_000, Remaining: 0, Share: 0, State: "unset"},
		CancelledRuns: []string{"wr-7"},
		History: []application.CapChange{
			{At: time.Date(2026, 11, 1, 8, 0, 0, 0, time.UTC), Author: "local", Kind: "tokens", New: ptr(1_000_000)},
		},
	}
}

// newBudgetRig serves the service of newRig with fakeBudgets on its Budgets port; LocalWrites stays nil, so every write
// passes writeGate.
func newBudgetRig(t *testing.T) (*rig, *fakeBudgets) {
	t.Helper()
	r := newRig(t)
	b := &fakeBudgets{readings: map[string]application.BudgetReading{"acme": acmeReading()}}
	r.svc.Budgets = b
	return r, b
}

// Spec dashboard-api « Reading a budget ».
func TestBudgetRoutesRead(t *testing.T) {
	r, b := newBudgetRig(t)

	t.Run("Reading a budget: the answer gives each cap, the end of the month, the cancelled runs and the history", func(t *testing.T) {
		status, body, _ := r.do(t, "GET", "/projects/acme/budget", nil)
		if status != 200 {
			t.Fatalf("statut %d (attendu 200) : %s", status, body)
		}
		got := decode(t, body)
		tokens, _ := got["tokens"].(map[string]any)
		if tokens["spent"] != float64(800_000) || tokens["cap"] != float64(1_000_000) || tokens["remaining"] != float64(200_000) || tokens["share"] != float64(80) || tokens["state"] != "warning" {
			t.Errorf("tokens = %v", tokens)
		}
		euros, _ := got["euros"].(map[string]any)
		if euros["spent"] != float64(12_000_000) || euros["cap"] != nil || euros["state"] != "unset" {
			t.Errorf("euros = %v", euros)
		}
		if got["project"] != "acme" || got["month_end"] != "2026-11-30T23:59:59Z" {
			t.Errorf("project %v month_end %v", got["project"], got["month_end"])
		}
		if runs, _ := got["cancelled_runs"].([]any); len(runs) != 1 || runs[0] != "wr-7" {
			t.Errorf("cancelled_runs = %v", got["cancelled_runs"])
		}
		if history, _ := got["history"].([]any); len(history) != 1 || history[0].(map[string]any)["author"] != "local" {
			t.Errorf("history = %v", got["history"])
		}
		assertMatches(t, "/components/schemas/BudgetReading", body)
	})

	t.Run("Changing the caps: the update reaches the operator and the answer is the reading after the change", func(t *testing.T) {
		status, body, _ := r.do(t, "PUT", "/projects/acme/budget", map[string]any{"tokens": 2_000_000, "euros_micros": nil})
		if status != 200 {
			t.Fatalf("statut %d (attendu 200) : %s", status, body)
		}
		if len(b.updates) != 1 || b.updates[0].Tokens == nil || *b.updates[0].Tokens != 2_000_000 || b.updates[0].EurosMicros != nil {
			t.Fatalf("updates = %+v", b.updates)
		}
		if tokens, _ := decode(t, body)["tokens"].(map[string]any); tokens["cap"] != float64(2_000_000) {
			t.Errorf("tokens = %v", tokens)
		}
		assertMatches(t, "/components/schemas/BudgetReading", body)
	})
}

// Spec dashboard-api « List with an unreadable project ».
func TestBudgetRoutesListWithAnUnreadableProject(t *testing.T) {
	r, b := newBudgetRig(t)
	beta := acmeReading()
	beta.Project = "beta"
	b.entries = []application.BudgetEntry{
		{Project: "acme", Refusal: &application.Refusal{Code: "budget_unreadable", Title: "Dépense illisible", Hint: "Vérifiez la table des prix de l'opérateur."}},
		{Project: "beta", Reading: &beta},
	}

	status, body, _ := r.do(t, "GET", "/budgets", nil)

	if status != 200 {
		t.Fatalf("statut %d (attendu 200) : %s", status, body)
	}
	list, _ := decode(t, body)["budgets"].([]any)
	if len(list) != 2 {
		t.Fatalf("budgets = %v", list)
	}
	acme, _ := list[0].(map[string]any)
	e, _ := acme["error"].(map[string]any)
	if acme["project"] != "acme" || e["code"] != "budget_unreadable" || e["title"] != "Dépense illisible" || e["hint"] != "Vérifiez la table des prix de l'opérateur." || acme["reading"] != nil {
		t.Errorf("entrée acme = %v", acme)
	}
	second, _ := list[1].(map[string]any)
	reading, _ := second["reading"].(map[string]any)
	if second["project"] != "beta" || reading["project"] != "beta" || second["error"] != nil {
		t.Errorf("entrée beta = %v", second)
	}
	assertMatches(t, "/components/schemas/BudgetList", body)
}

// Spec dashboard-api « Readable budget errors »: « Cap of zero », « Other refusal of the operator », and the slice cases
// of an unreadable spend on a budget route and of an empty code.
func TestBudgetRoutesErrorCodes(t *testing.T) {
	cases := []struct {
		name       string
		method     string
		err        error
		wantStatus int
		wantCode   string
		wantTitle  string
		refusal    string
	}{
		{"Cap of zero: 422 budget_invalid with the refusal", "PUT", refusedWith(422, "budget_invalid", "Plafond refusé", "Saisissez un montant supérieur à zéro, ou laissez le champ vide."), 422, "budget_invalid", "Cap refused", "budget_invalid"},
		{"Unreadable spend on a budget route: 503 budget_unreadable with the refusal", "GET", refusedWith(503, "budget_unreadable", "Dépense illisible", "Vérifiez la table des prix de l'opérateur."), 503, "budget_unreadable", "Spend unreadable", "budget_unreadable"},
		{"Other refusal of the operator: 401 unauthorized answers 502 operator_refused", "GET", refusedWith(401, "unauthorized", "Jeton refusé", "Vérifiez le jeton d'API du tableau de bord."), 502, "operator_refused", "Operator refused", "unauthorized"},
		{"Refusal with an empty code answers 502 operator_refused", "GET", refusedWith(500, "", "Erreur de l'opérateur", "Consultez les journaux de l'opérateur."), 502, "operator_refused", "Operator refused", ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			r, b := newBudgetRig(t)
			b.getErr, b.setErr = c.err, c.err
			var body any
			if c.method == "PUT" {
				body = map[string]any{"tokens": nil, "euros_micros": 0}
			}

			status, out, _ := r.do(t, c.method, "/projects/acme/budget", body)

			p := problemOf(t, status, out, c.wantStatus, c.wantCode)
			if p["title"] != c.wantTitle {
				t.Errorf("title = %v, attendu %s", p["title"], c.wantTitle)
			}
			refusal, _ := p["refusal"].(map[string]any)
			code, title, hint := c.err.(*statusRefused).Refusal()
			if refusal == nil || refusal["code"] != code || refusal["title"] != title || refusal["hint"] != hint || code != c.refusal {
				t.Errorf("refusal = %v", p["refusal"])
			}
		})
	}
}

// Spec dashboard-api « Unknown project ».
func TestBudgetRoutesUnknownProject(t *testing.T) {
	r, b := newBudgetRig(t)
	b.getErr = refusedWith(404, "project_unknown", "Projet inconnu", "Vérifiez le nom du projet dans l'adresse.")

	status, body, _ := r.do(t, "GET", "/projects/inconnu/budget", nil)

	p := problemOf(t, status, body, 404, "project_unknown")
	if p["title"] != "Unknown project" {
		t.Errorf("title = %v", p["title"])
	}
	if refusal, _ := p["refusal"].(map[string]any); refusal["code"] != "project_unknown" {
		t.Errorf("refusal = %v", p["refusal"])
	}
}
