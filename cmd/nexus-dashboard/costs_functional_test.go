package main

import (
	"encoding/json"
	"net/http"
	"testing"
)

// The costs routes are served by the assembled dashboard, under /api/costs, over the runs it holds and the items of its
// database: a dashboard that has read no run gives an empty month and knows no run.
func TestCostRoutesAreMounted(t *testing.T) {
	d := newDashboard(t)

	t.Run("a month without a run answers 200 with an empty month", func(t *testing.T) {
		status, body := d.call(t, "GET", "/api/costs/months/2026-11", nil, "")
		if status != http.StatusOK {
			t.Fatalf("GET /api/costs/months/2026-11 = %d %s, want 200", status, body)
		}
		var month struct {
			Month string
			Total struct {
				TotalMicros int64 `json:"total_micros"`
				Runs        int
			}
			Projects []json.RawMessage
			Models   []json.RawMessage
			Changes  []json.RawMessage
		}
		if err := json.Unmarshal(body, &month); err != nil {
			t.Fatalf("month body %s: %v", body, err)
		}
		if month.Month != "2026-11" || month.Total.TotalMicros != 0 || month.Total.Runs != 0 ||
			month.Projects == nil || len(month.Projects) != 0 || month.Models == nil || len(month.Models) != 0 ||
			month.Changes == nil || len(month.Changes) != 0 {
			t.Errorf("month = %s, want 2026-11 with a zero total and empty projects, models and changes", body)
		}
	})

	t.Run("an unknown run answers 404 run_not_found", func(t *testing.T) {
		status, body := d.call(t, "GET", "/api/costs/runs/none", nil, "")
		var problem struct{ Code string }
		_ = json.Unmarshal(body, &problem)
		if status != http.StatusNotFound || problem.Code != "run_not_found" {
			t.Errorf("GET /api/costs/runs/none = %d %s, want 404 run_not_found", status, body)
		}
	})
}
