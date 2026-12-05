package httpapi_test

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/gplanchat/susan/internal/projects/application"
)

// costSource is a fake RunCosts: it returns costs, or err.
type costSource struct {
	costs []application.PastCost
	err   error
}

func (c costSource) Recent(context.Context, string, string, int) ([]application.PastCost, error) {
	return c.costs, c.err
}

func sameJSON(t *testing.T, got []byte, want string) {
	t.Helper()
	var g, w any
	if err := json.Unmarshal(got, &g); err != nil {
		t.Fatalf("the body is not JSON: %s", got)
	}
	_ = json.Unmarshal([]byte(want), &w)
	if !reflect.DeepEqual(g, w) {
		t.Errorf("body %s, want %s", got, want)
	}
}

// Spec dashboard-api « Cost estimate of a workflow ».
func TestEstimateRoute(t *testing.T) {
	const path = "/estimates?project=susan&workflow=openspec-tdd/flow-apply"

	t.Run("Three past runs: runs 3 and the median of the totals and of the tokens", func(t *testing.T) {
		r := newRig(t)
		r.svc.Costs = costSource{costs: []application.PastCost{
			{TotalMicros: 300000, Tokens: 100}, {TotalMicros: 1100000, Tokens: 300}, {TotalMicros: 500000, Tokens: 200},
		}}

		status, body, _ := r.do(t, "GET", path, nil)

		if status != 200 {
			t.Fatalf("GET %s: %d %s, want 200", path, status, body)
		}
		sameJSON(t, body, `{"runs":3,"median":{"totalMicros":500000,"tokens":200}}`)
		assertMatches(t, "/components/schemas/Estimate", body)
	})

	for _, c := range []struct {
		name   string
		source application.RunCosts
	}{
		{"No history: without cost source, runs 0 and median null", nil},
		{"No history: a source with no run, runs 0 and median null", costSource{}},
	} {
		t.Run(c.name, func(t *testing.T) {
			r := newRig(t)
			r.svc.Costs = c.source

			status, body, _ := r.do(t, "GET", path, nil)

			if status != 200 {
				t.Fatalf("GET %s: %d %s, want 200", path, status, body)
			}
			sameJSON(t, body, `{"runs":0,"median":null}`)
			assertMatches(t, "/components/schemas/Estimate", body)
		})
	}

	for _, c := range []struct{ name, path string }{
		{"Missing parameter: without workflow, 400 missing_parameter", "/estimates?project=susan"},
		{"Missing parameter: an empty workflow, 400 missing_parameter", "/estimates?project=susan&workflow="},
	} {
		t.Run(c.name, func(t *testing.T) {
			r := newRig(t)
			r.svc.Costs = costSource{}

			status, body, _ := r.do(t, "GET", c.path, nil)

			problemOf(t, status, body, 400, "missing_parameter")
		})
	}

	t.Run("a failing cost source answers 500 internal_error, the cause logged and kept out of the body", func(t *testing.T) {
		r := newRig(t)
		r.svc.Costs = costSource{err: errors.New("dial tcp 10.0.0.7:5432: connection refused")}

		status, body, _ := r.do(t, "GET", path, nil)

		problemOf(t, status, body, 500, "internal_error")
		if strings.Contains(string(body), "10.0.0.7") {
			t.Errorf("the body carries the cause: %s", body)
		}
		if !strings.Contains(r.logs.String(), "10.0.0.7") {
			t.Errorf("the log does not carry the cause: %s", r.logs.String())
		}
	})
}
