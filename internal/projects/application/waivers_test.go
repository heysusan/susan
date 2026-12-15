package application_test

import (
	"context"
	"testing"
	"time"

	"github.com/gplanchat/susan/internal/projects/application"
	"github.com/gplanchat/susan/internal/projects/domain"
)

// exportCSVLine is the registry line of the waiver that grantWaiver records at now for export-csv.
const exportCSVLine = `- {change: export-csv, gate: scope, reason: "Fichier généré hors du change", author: "Grégory", granted: 2026-11-02, expires: 2026-12-02}` + "\n"

// waiversEnv is newEnv with the waiver repository, a starter and the item w of project p and change export-csv.
func waiversEnv(t *testing.T) (*env, *fakeStarter) {
	t.Helper()
	e := newEnv(t)
	starter := &fakeStarter{}
	e.svc.Runs, e.svc.Links, e.svc.RunItems = starter, e.store.Links(), e.store.Links()
	e.svc.Waivers = e.store.Waivers()
	item, err := domain.NewItem(domain.ItemSpec{
		ID: "w", Type: domain.Task, Title: "w", Priority: domain.P2, Project: "p", Change: "export-csv",
		Creator: domain.Creator{Kind: domain.Human, Name: "gregory"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := e.store.Items().Save(context.Background(), item); err != nil {
		t.Fatal(err)
	}
	return e, starter
}

// grantWaiver records a waiver of gate scope for change of project p, granted at at for days days.
func grantWaiver(t *testing.T, e *env, change string, days int, at time.Time) {
	t.Helper()
	w, err := domain.NewWaiver("w", "p", change, "scope", "Fichier généré hors du change", "Grégory", days, at)
	if err != nil {
		t.Fatal(err)
	}
	if err := e.store.Waivers().Add(context.Background(), w); err != nil {
		t.Fatal(err)
	}
}

func TestWaiversInputOnStartRun(t *testing.T) {
	e, starter := waiversEnv(t)
	grantWaiver(t, e, "export-csv", 30, now)
	grantWaiver(t, e, "import-xml", 30, now)

	_, err := e.svc.StartRun(context.Background(), "w", application.StartSpec{
		Project: "p", Workflow: "openspec-tdd/flow-update", Inputs: map[string]string{"change": "export-csv"},
	})

	if err != nil || len(starter.started) != 1 {
		t.Fatalf("error %v, starts %+v", err, starter.started)
	}
	in := starter.started[0].Inputs
	if got := in["nexus.waivers"]; got != exportCSVLine {
		t.Errorf("nexus.waivers = %q, want %q", got, exportCSVLine)
	}
	if in["change"] != "export-csv" {
		t.Errorf("inputs: %v, want change kept", in)
	}
}

func TestWaiversInputOnStartRunFor(t *testing.T) {
	e, starter := waiversEnv(t)
	grantWaiver(t, e, "export-csv", 30, now)
	grantWaiver(t, e, "import-xml", 30, now)

	_, err := e.svc.StartRunFor(context.Background(), application.RunOrder{
		Project: "p", Workflow: "openspec-tdd/flow-update", Item: "w", Inputs: map[string]string{"change": "export-csv"},
	})

	if err != nil || len(starter.started) != 1 {
		t.Fatalf("error %v, starts %+v", err, starter.started)
	}
	if got := starter.started[0].Inputs["nexus.waivers"]; got != exportCSVLine {
		t.Errorf("nexus.waivers = %q, want %q", got, exportCSVLine)
	}
}

func TestWaiversInputOnResume(t *testing.T) {
	ctx := context.Background()
	e, _ := waiversEnv(t)
	q, _, err := e.svc.Deposit(ctx, deposit("w"))
	if err != nil {
		t.Fatal(err)
	}
	// Granted the day after the question: only a read at the resumption sees it.
	e.now = now.AddDate(0, 0, 1)
	grantWaiver(t, e, "export-csv", 30, e.now)

	if err := e.svc.Answer(ctx, q.ID(), "proceed"); err != nil {
		t.Fatal(err)
	}

	if len(e.resumer.orders) != 1 {
		t.Fatalf("orders: %+v", e.resumer.orders)
	}
	in := e.resumer.orders[0].Inputs
	want := `- {change: export-csv, gate: scope, reason: "Fichier généré hors du change", author: "Grégory", granted: 2026-11-03, expires: 2026-12-03}` + "\n"
	if in["reponse_1"] != "proceed" || in["nexus.waivers"] != want || len(in) != 2 {
		t.Errorf("inputs: %q, want reponse_1 proceed and nexus.waivers %q", in, want)
	}
}

func TestNoWaiversInput(t *testing.T) {
	t.Run("expired waiver left out", func(t *testing.T) {
		e, starter := waiversEnv(t)
		// Expires the day before now.
		grantWaiver(t, e, "export-csv", 29, now.AddDate(0, 0, -30))

		_, err := e.svc.StartRun(context.Background(), "w", application.StartSpec{
			Project: "p", Workflow: "openspec-tdd/flow-update", Inputs: map[string]string{"change": "export-csv"},
		})

		if err != nil || len(starter.started) != 1 {
			t.Fatalf("error %v, starts %+v", err, starter.started)
		}
		if got, ok := starter.started[0].Inputs["nexus.waivers"]; ok {
			t.Errorf("nexus.waivers = %q, want no input", got)
		}
		if starter.started[0].Inputs["change"] != "export-csv" {
			t.Errorf("inputs: %v, want change kept", starter.started[0].Inputs)
		}
	})

	t.Run("item without change", func(t *testing.T) {
		e, starter := waiversEnv(t)
		grantWaiver(t, e, "export-csv", 30, now)

		_, err := e.svc.StartRun(context.Background(), "a", application.StartSpec{
			Project: "p", Workflow: "factory/ask", Inputs: map[string]string{"x": "1"},
		})

		if err != nil || len(starter.started) != 1 {
			t.Fatalf("error %v, starts %+v", err, starter.started)
		}
		if got, ok := starter.started[0].Inputs["nexus.waivers"]; ok {
			t.Errorf("nexus.waivers = %q, want no input", got)
		}
		if starter.started[0].Inputs["x"] != "1" {
			t.Errorf("inputs: %v, want x kept", starter.started[0].Inputs)
		}
	})
}
