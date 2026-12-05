package httpapi_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gplanchat/susan/internal/costs/application"
	"github.com/gplanchat/susan/internal/costs/domain"
	"github.com/gplanchat/susan/internal/costs/ui/httpapi"
)

var (
	now = time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)
	nov = time.Date(2026, 11, 10, 9, 0, 0, 0, time.UTC)
	oct = time.Date(2026, 10, 10, 9, 0, 0, 0, time.UTC)
	// 0.04 euro per core hour and 0.01 euro per GiB hour: r1 reserves 1 core and 1 GiB for one hour, 50 000 micros.
	rates = &domain.Rates{CoreHour: 40_000, GiBHour: 10_000}
)

type memRuns struct {
	runs []domain.RunFacts
	err  error
}

func (m memRuns) All(context.Context) ([]domain.RunFacts, error) { return m.runs, m.err }

type memItems struct {
	items []domain.ItemRuns
	err   error
}

func (m memItems) All(context.Context) ([]domain.ItemRuns, error) { return m.items, m.err }

// unitTable prices the model `m` (label « Model M ») at 1 euro per million tokens: n tokens cost n micros.
func unitTable(t *testing.T) domain.PriceTable {
	t.Helper()
	table, err := domain.NewPriceTable([]domain.Price{{
		Model: "m", Label: "Model M", Since: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC),
		Input: 1_000_000, Output: 1_000_000, Cache: 1_000_000,
	}})
	if err != nil {
		t.Fatalf("NewPriceTable error = %v", err)
	}
	return table
}

func run(id, project string, at time.Time, usage ...domain.ModelUsage) domain.RunFacts {
	return domain.RunFacts{ID: id, Project: project, StartedAt: at, FinishedAt: at.Add(time.Hour), Usage: usage}
}

func tokens(model string, n int64) domain.ModelUsage {
	return domain.ModelUsage{Model: model, Total: n}
}

func fixtureRuns() []domain.RunFacts {
	r1 := run("r1", "susan", nov, tokens("m", 1_000_000))
	r1.Reserved = &domain.Reservation{CPUMilli: 1000, MemoryBytes: 1 << 30}
	return []domain.RunFacts{
		r1,
		run("r2", "susan", nov, tokens("m", 500_000)),
		run("r3", "susan", nov, tokens("m", 250_000)),
		// x has no price: its tokens count, its amount is null.
		run("r5", "alpha", nov, tokens("m", 100_000), tokens("x", 7_000)),
		run("r0", "other", oct, tokens("m", 300_000)),
	}
}

var fixtureItems = []domain.ItemRuns{
	{ID: "a", Change: "export-csv", Runs: []string{"r1", "r2"}},
	{ID: "b", Change: "export-csv", Runs: []string{"r3"}},
	{ID: "c", Change: "import", Runs: []string{"r5"}},
}

func handler(t *testing.T, runs application.Runs, items application.Items, logs io.Writer) http.Handler {
	t.Helper()
	svc := &application.Service{Runs: runs, Items: items, Prices: unitTable(t), Rates: rates, Now: func() time.Time { return now }}
	return httpapi.NewServer(svc, slog.New(slog.NewTextHandler(logs, nil))).Handler()
}

func get(t *testing.T, h http.Handler, target string) (int, string, []byte) {
	t.Helper()
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, target, nil))
	raw, _ := io.ReadAll(rec.Body)
	return rec.Code, rec.Header().Get("Content-Type"), raw
}

type modelBody struct {
	Model        string `json:"model"`
	Label        string `json:"label"`
	Tokens       int64  `json:"tokens"`
	AmountMicros *int64 `json:"amount_micros"`
	Estimated    bool   `json:"estimated"`
}

type costBody struct {
	ModelMicros int64 `json:"model_micros"`
	Cluster     struct {
		Status        string `json:"status"`
		AmountMicros  int64  `json:"amount_micros"`
		Ongoing       bool   `json:"ongoing"`
		CPUMillicores int64  `json:"cpu_millicores"`
		MemoryBytes   int64  `json:"memory_bytes"`
		Seconds       int64  `json:"seconds"`
	} `json:"cluster"`
	TotalMicros    int64       `json:"total_micros"`
	Tokens         int64       `json:"tokens"`
	UnpricedTokens int64       `json:"unpriced_tokens"`
	Estimated      bool        `json:"estimated"`
	Models         []modelBody `json:"models"`
	Runs           int         `json:"runs"`
}

type monthBody struct {
	Total    costBody `json:"total"`
	Projects []struct {
		Project string   `json:"project"`
		Cost    costBody `json:"cost"`
	} `json:"projects"`
	Models  []modelBody `json:"models"`
	Changes []struct {
		Change string   `json:"change"`
		Cost   costBody `json:"cost"`
	} `json:"changes"`
}

type problemBody struct {
	Code   string `json:"code"`
	Status int    `json:"status"`
}

func decode(t *testing.T, raw []byte, v any) {
	t.Helper()
	if err := json.Unmarshal(raw, v); err != nil {
		t.Fatalf("body %s is not the expected JSON: %v", raw, err)
	}
}

func TestCostsRoutes(t *testing.T) {
	h := handler(t, memRuns{runs: fixtureRuns()}, memItems{items: fixtureItems}, io.Discard)

	t.Run("cost of a run gives the model cost, the cluster cost with its status, the total and the models with their label", func(t *testing.T) {
		code, ctype, raw := get(t, h, "/costs/runs/r1")
		if code != http.StatusOK || !strings.HasPrefix(ctype, "application/json") {
			t.Fatalf("GET /costs/runs/r1 = %d %s %s, want 200 application/json", code, ctype, raw)
		}
		var c costBody
		decode(t, raw, &c)
		if c.ModelMicros != 1_000_000 || c.TotalMicros != 1_050_000 || c.Tokens != 1_000_000 {
			t.Errorf("model %d total %d tokens %d, want 1000000, 1050000, 1000000", c.ModelMicros, c.TotalMicros, c.Tokens)
		}
		cl := c.Cluster
		if cl.Status != "priced" || cl.AmountMicros != 50_000 || cl.CPUMillicores != 1000 || cl.MemoryBytes != 1<<30 || cl.Seconds != 3600 || cl.Ongoing {
			t.Errorf("cluster = %+v, want priced 50000 for 1000 millicores, 1 GiB, 3600 s, not ongoing", cl)
		}
		if len(c.Models) != 1 || c.Models[0].Model != "m" || c.Models[0].Label != "Model M" || c.Models[0].Tokens != 1_000_000 ||
			c.Models[0].AmountMicros == nil || *c.Models[0].AmountMicros != 1_000_000 {
			t.Errorf("models = %+v, want m labelled Model M, 1000000 tokens for 1000000 micros", c.Models)
		}
	})

	t.Run("cost of an item counts its two runs", func(t *testing.T) {
		code, _, raw := get(t, h, "/costs/items/a")
		if code != http.StatusOK {
			t.Fatalf("GET /costs/items/a = %d %s, want 200", code, raw)
		}
		var c costBody
		decode(t, raw, &c)
		if c.Runs != 2 || c.TotalMicros != 1_550_000 {
			t.Errorf("runs %d total %d, want 2 runs at 1550000", c.Runs, c.TotalMicros)
		}
	})

	t.Run("costs of a month give the projects, the models and the changes in order", func(t *testing.T) {
		code, _, raw := get(t, h, "/costs/months/2026-11")
		if code != http.StatusOK {
			t.Fatalf("GET /costs/months/2026-11 = %d %s, want 200", code, raw)
		}
		var m monthBody
		decode(t, raw, &m)
		if m.Total.TotalMicros != 1_900_000 {
			t.Errorf("total = %d, want 1900000 (the October run left out)", m.Total.TotalMicros)
		}
		if len(m.Projects) != 2 || m.Projects[0].Project != "alpha" || m.Projects[1].Project != "susan" ||
			m.Projects[1].Cost.TotalMicros != 1_800_000 {
			t.Errorf("projects = %+v, want alpha then susan at 1800000", m.Projects)
		}
		if len(m.Models) != 2 || m.Models[0].Model != "m" || m.Models[0].Label != "Model M" ||
			m.Models[1].Model != "x" || m.Models[1].Label != "x" || m.Models[1].AmountMicros != nil || m.Models[1].Tokens != 7_000 {
			t.Errorf("models = %+v, want m labelled Model M, then x with no amount", m.Models)
		}
		if len(m.Changes) != 2 || m.Changes[0].Change != "export-csv" || m.Changes[0].Cost.TotalMicros != 1_800_000 ||
			m.Changes[1].Change != "import" || m.Changes[1].Cost.TotalMicros != 100_000 {
			t.Errorf("changes = %+v, want export-csv at 1800000 then import at 100000", m.Changes)
		}
	})
}

func TestCostsRoutesErrors(t *testing.T) {
	cases := []struct {
		name, target string
		status       int
		code         string
	}{
		{"a month 13 is a malformed month", "/costs/months/2026-13", http.StatusBadRequest, "invalid_month"},
		{"a month name is a malformed month", "/costs/months/nov", http.StatusBadRequest, "invalid_month"},
		{"an unknown run is not found", "/costs/runs/nope", http.StatusNotFound, "run_not_found"},
		{"an unknown item is not found", "/costs/items/nope", http.StatusNotFound, "item_not_found"},
	}
	h := handler(t, memRuns{runs: fixtureRuns()}, memItems{items: fixtureItems}, io.Discard)
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			code, ctype, raw := get(t, h, tc.target)
			if code != tc.status || !strings.HasPrefix(ctype, "application/problem+json") {
				t.Fatalf("GET %s = %d %s %s, want %d application/problem+json", tc.target, code, ctype, raw, tc.status)
			}
			var p problemBody
			decode(t, raw, &p)
			if p.Code != tc.code || p.Status != tc.status {
				t.Errorf("problem = %+v, want code %s status %d", p, tc.code, tc.status)
			}
		})
	}

	t.Run("a failing port answers 500 with no cause in the body", func(t *testing.T) {
		const secret = "/secret/path/runs.json: permission denied"
		logs := &strings.Builder{}
		h := handler(t, memRuns{err: errors.New(secret)}, memItems{items: fixtureItems}, logs)
		for _, target := range []string{"/costs/runs/r1", "/costs/items/a", "/costs/months/2026-11"} {
			code, ctype, raw := get(t, h, target)
			if code != http.StatusInternalServerError || !strings.HasPrefix(ctype, "application/problem+json") {
				t.Fatalf("GET %s = %d %s %s, want 500 application/problem+json", target, code, ctype, raw)
			}
			var p problemBody
			decode(t, raw, &p)
			if p.Code != "internal_error" {
				t.Errorf("GET %s code = %q, want internal_error", target, p.Code)
			}
			if strings.Contains(string(raw), "secret") || strings.Contains(string(raw), "permission denied") {
				t.Errorf("GET %s body %s shows the cause", target, raw)
			}
		}
		if !strings.Contains(logs.String(), "permission denied") {
			t.Errorf("logs %q do not hold the cause", logs.String())
		}
	})
}
