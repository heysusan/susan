package domain

import (
	"sort"
	"time"
)

// UnknownLabel stands for a provider or a model the source does not give (the AWF 0.11.0 state file has neither).
const UnknownLabel = "unknown"

// Consumption is the token use of one agent step of a run. The breakdown is kept only when the source gave it:
// otherwise Input, Output and Cache are zero and BreakdownKnown is false, never an estimate.
type Consumption struct {
	Run     RunID
	Project ProjectID
	// Emitter and Seq identify the report: a resend counts once. An empty emitter is the agent.
	Emitter              Emitter
	Seq                  uint64
	Step                 string
	Provider, Model      string
	Total                uint64
	Input, Output, Cache uint64
	BreakdownKnown       bool
	At                   time.Time
}

// NewConsumption normalizes a report from an agent: empty provider or model become UnknownLabel, and a breakdown that
// is not marked known is dropped.
func NewConsumption(c Consumption) Consumption {
	if c.Emitter == "" {
		c.Emitter = EmitterAgent
	}
	if c.Provider == "" {
		c.Provider = UnknownLabel
	}
	if c.Model == "" {
		c.Model = UnknownLabel
	}
	if !c.BreakdownKnown {
		c.Input, c.Output, c.Cache = 0, 0, 0
	}
	return c
}

// UsageQuery selects consumption from From (included) to To (excluded; zero means no end). Project narrows to one
// project when set. Daily splits the result by UTC day.
type UsageQuery struct {
	From, To time.Time
	Project  ProjectID
	Daily    bool
}

// Bucket is the consumption of one project and model, in one day when the query is daily (Day is then the UTC midnight).
// Input, Output and Cache add up only the calls with a known breakdown; UnknownBreakdown is the total of the others.
type Bucket struct {
	Project              ProjectID
	Model                string
	Day                  time.Time
	Calls                int
	Runs                 int // distinct runs that made the calls
	Total                uint64
	Input, Output, Cache uint64
	UnknownBreakdown     uint64
}

// Aggregate groups the consumption by project, model and (optionally) day, in a stable order.
func Aggregate(records []Consumption, q UsageQuery) []Bucket {
	type key struct {
		project ProjectID
		model   string
		day     time.Time
	}
	sums := map[key]*Bucket{}
	runs := map[key]map[RunID]bool{}
	for _, c := range records {
		if c.At.Before(q.From) || (!q.To.IsZero() && !c.At.Before(q.To)) || (q.Project != "" && c.Project != q.Project) {
			continue
		}
		k := key{project: c.Project, model: c.Model}
		if q.Daily {
			y, m, d := c.At.UTC().Date()
			k.day = time.Date(y, m, d, 0, 0, 0, 0, time.UTC)
		}
		b := sums[k]
		if b == nil {
			b = &Bucket{Project: k.project, Model: k.model, Day: k.day}
			sums[k] = b
		}
		if runs[k] == nil {
			runs[k] = map[RunID]bool{}
		}
		runs[k][c.Run] = true
		b.Calls++
		b.Total += c.Total
		if c.BreakdownKnown {
			b.Input, b.Output, b.Cache = b.Input+c.Input, b.Output+c.Output, b.Cache+c.Cache
		} else {
			b.UnknownBreakdown += c.Total
		}
	}
	out := make([]Bucket, 0, len(sums))
	for k, b := range sums {
		b.Runs = len(runs[k])
		out = append(out, *b)
	}
	sort.Slice(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if a.Day != b.Day {
			return a.Day.Before(b.Day)
		}
		if a.Project != b.Project {
			return a.Project < b.Project
		}
		return a.Model < b.Model
	})
	return out
}

// ModelUsage is the token use of one model in one run. Input, Output and Cache are zero and BreakdownKnown is false as
// soon as one call of that model gave only a total.
type ModelUsage struct {
	Model                string
	Total                uint64
	Input, Output, Cache uint64
	BreakdownKnown       bool
}

// UsageByModel groups the calls of each run by model, ordered by model name.
func UsageByModel(records []Consumption) map[RunID][]ModelUsage {
	type key struct {
		run   RunID
		model string
	}
	sums := map[key]*ModelUsage{}
	for _, c := range records {
		k := key{run: c.Run, model: c.Model}
		u := sums[k]
		if u == nil {
			u = &ModelUsage{Model: c.Model, BreakdownKnown: true}
			sums[k] = u
		}
		u.Total += c.Total
		if c.BreakdownKnown && u.BreakdownKnown {
			u.Input, u.Output, u.Cache = u.Input+c.Input, u.Output+c.Output, u.Cache+c.Cache
		} else {
			u.Input, u.Output, u.Cache, u.BreakdownKnown = 0, 0, 0, false
		}
	}
	out := map[RunID][]ModelUsage{}
	for k, u := range sums {
		out[k.run] = append(out[k.run], *u)
	}
	for _, models := range out {
		sort.Slice(models, func(i, j int) bool { return models[i].Model < models[j].Model })
	}
	return out
}
