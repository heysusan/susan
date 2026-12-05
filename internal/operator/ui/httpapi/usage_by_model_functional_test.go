package httpapi_test

import (
	"reflect"
	"testing"

	"github.com/gplanchat/susan/internal/operator/application"
	"github.com/gplanchat/susan/internal/operator/domain"
)

// The calls of task 1.1.1: two calls of claude-sonnet-5-5 with a breakdown, one of claude-haiku-5-5 with a total only.
func twoModelsUsage() application.RunUsage {
	records := []domain.Consumption{
		domain.NewConsumption(domain.Consumption{Run: "r1", Seq: 1, Model: "claude-sonnet-5-5", Total: 110, Input: 100, Output: 10, BreakdownKnown: true}),
		domain.NewConsumption(domain.Consumption{Run: "r1", Seq: 2, Model: "claude-haiku-5-5", Total: 300}),
		domain.NewConsumption(domain.Consumption{Run: "r1", Seq: 3, Model: "claude-sonnet-5-5", Total: 75, Input: 50, Output: 5, Cache: 20, BreakdownKnown: true}),
	}
	return application.RunUsage{Total: 485, Models: domain.UsageByModel(records)["r1"]}
}

var wantUsageByModel = []any{
	map[string]any{"model": "claude-haiku-5-5", "tokens": map[string]any{"total": float64(300), "breakdown": "unknown"}},
	map[string]any{"model": "claude-sonnet-5-5", "tokens": map[string]any{"total": float64(185), "breakdown": map[string]any{
		"input": float64(150), "output": float64(15), "cache": float64(20),
	}}},
}

// Spec usage-collection, « Two models in one run ».
func TestRunReadCarriesUsageByModel(t *testing.T) {
	t.Run("two models in one run", func(t *testing.T) {
		r := newRig(t)
		r.op.details["r1"] = detail(failedRun(t, "r1"), 0, twoModelsUsage())

		got := decode(t, r.do("GET", "/v1/runs/r1", ""))

		if !reflect.DeepEqual(got["usage_by_model"], wantUsageByModel) {
			t.Errorf("got usage_by_model %#v, want %#v", got["usage_by_model"], wantUsageByModel)
		}
	})

	t.Run("a run without call lists no model", func(t *testing.T) {
		r := newRig(t)
		r.op.details["r2"] = detail(queuedRun(t, "r2"), 1, application.RunUsage{BreakdownKnown: true, Models: []domain.ModelUsage{}})

		rec := r.do("GET", "/v1/runs/r2", "")

		got, ok := decode(t, rec)["usage_by_model"].([]any)
		if !ok || len(got) != 0 {
			t.Errorf("got usage_by_model %#v in %s, want []", decode(t, rec)["usage_by_model"], rec.Body)
		}
	})

	t.Run("the list of runs carries the same field", func(t *testing.T) {
		r := newRig(t)
		r.op.list = []application.Detail{detail(failedRun(t, "r1"), 0, twoModelsUsage())}

		runs, _ := decode(t, r.do("GET", "/v1/runs", ""))["runs"].([]any)

		if len(runs) != 1 {
			t.Fatalf("got runs %#v", runs)
		}
		if got := runs[0].(map[string]any)["usage_by_model"]; !reflect.DeepEqual(got, wantUsageByModel) {
			t.Errorf("got usage_by_model %#v, want %#v", got, wantUsageByModel)
		}
	})
}
