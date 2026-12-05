package domain

import (
	"cmp"
	"slices"
	"time"
)

// ItemRuns is an item of the backlog, the change it carries and the runs linked to it.
type ItemRuns struct {
	ID, Change string
	Runs       []string
}

// ProjectCost is the cost of a project in a month.
type ProjectCost struct {
	Project string
	Cost    Cost
}

// ChangeCost is the cost of a change.
type ChangeCost struct {
	Change string
	Cost   Cost
}

// MonthCosts is the cost of a calendar month in UTC.
type MonthCosts struct {
	Month    time.Time
	Total    Cost
	Projects []ProjectCost
	Models   []ModelLine
	Changes  []ChangeCost
}

// ItemCost sums the costs of the runs of an item. A run missing from costs counts for nothing.
func ItemCost(item ItemRuns, costs map[string]Cost) Cost {
	return runsCost(item.Runs, costs)
}

func runsCost(ids []string, costs map[string]Cost) Cost {
	var picked []Cost
	seen := map[string]bool{}
	for _, id := range ids {
		if c, ok := costs[id]; ok && !seen[id] {
			seen[id] = true
			picked = append(picked, c)
		}
	}
	return Sum(picked)
}

// ChangeCosts sums the distinct runs of the items of each change, ordered by decreasing total then name.
func ChangeCosts(items []ItemRuns, costs map[string]Cost) []ChangeCost {
	runs := map[string][]string{}
	var names []string
	for _, it := range items {
		if it.Change == "" {
			continue
		}
		if _, ok := runs[it.Change]; !ok {
			names = append(names, it.Change)
		}
		runs[it.Change] = append(runs[it.Change], it.Runs...)
	}
	var out []ChangeCost
	for _, name := range names {
		if c := runsCost(runs[name], costs); c.Runs > 0 {
			out = append(out, ChangeCost{Change: name, Cost: c})
		}
	}
	slices.SortFunc(out, func(a, b ChangeCost) int {
		return cmp.Or(cmp.Compare(b.Cost.Total, a.Cost.Total), cmp.Compare(a.Change, b.Change))
	})
	return out
}

// Month gives the costs of the runs started in the month, in UTC.
func Month(month time.Time, runs []RunFacts, items []ItemRuns, t PriceTable, rates *Rates, now time.Time) MonthCosts {
	month = month.UTC()
	start := time.Date(month.Year(), month.Month(), 1, 0, 0, 0, 0, time.UTC)
	end := start.AddDate(0, 1, 0)
	costs := map[string]Cost{}
	byProject := map[string][]Cost{}
	var all []Cost
	for _, r := range runs {
		at := r.StartedAt.UTC()
		if at.Before(start) || !at.Before(end) {
			continue
		}
		c := RunCost(r, t, rates, now)
		costs[r.ID] = c
		byProject[r.Project] = append(byProject[r.Project], c)
		all = append(all, c)
	}
	m := MonthCosts{Month: start, Total: Sum(all), Changes: ChangeCosts(items, costs)}
	m.Models = m.Total.Models
	for p, cs := range byProject {
		m.Projects = append(m.Projects, ProjectCost{Project: p, Cost: Sum(cs)})
	}
	slices.SortFunc(m.Projects, func(a, b ProjectCost) int { return cmp.Compare(a.Project, b.Project) })
	return m
}
