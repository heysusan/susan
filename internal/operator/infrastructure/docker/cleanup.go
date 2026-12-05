package docker

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"slices"

	"github.com/gplanchat/susan/internal/operator/domain"
)

// Everything a run creates carries the label of the run: its leftovers are found and removed by that label, whatever the
// operator remembers.

// labelled lists the names of the objects of a kind (containers, volumes, networks) whose labels match the filters.
func (e *Executor) labelled(ctx context.Context, kind string, filters ...string) ([]string, []map[string]string, error) {
	query, _ := json.Marshal(map[string][]string{"label": filters}) // a map of strings always marshals
	p := "/" + kind
	values := url.Values{"filters": {string(query)}}
	if kind == "containers" {
		p, values["all"] = "/containers/json", []string{"1"}
	}
	status, body, err := e.call(ctx, "list", http.MethodGet, p, values, "", nil)
	if err != nil {
		return nil, nil, err
	} else if status != http.StatusOK {
		return nil, nil, unexpected("list", status, body)
	}
	var items []struct {
		ID     string `json:"Id"`
		Name   string
		Labels map[string]string
	}
	if kind == "volumes" {
		var answer struct {
			Volumes []struct {
				Name   string
				Labels map[string]string
			}
		}
		err = json.Unmarshal(body, &answer)
		for _, v := range answer.Volumes {
			items = append(items, struct {
				ID     string `json:"Id"`
				Name   string
				Labels map[string]string
			}{Name: v.Name, Labels: v.Labels})
		}
	} else {
		err = json.Unmarshal(body, &items)
	}
	if err != nil {
		return nil, nil, &EngineError{Op: "list", Status: status, Err: err}
	}
	names, labels := make([]string, 0, len(items)), make([]map[string]string, 0, len(items))
	for _, it := range items {
		name := it.Name
		if name == "" {
			name = it.ID
		}
		names, labels = append(names, name), append(labels, it.Labels)
	}
	return names, labels, nil
}

// removeAll removes the objects of a kind that carry the label of the run and match the extra filters. What is already
// gone is not an error.
func (e *Executor) removeAll(ctx context.Context, id domain.RunID, kind string, filters ...string) error {
	names, _, err := e.labelled(ctx, kind, append([]string{runLabel + "=" + string(id)}, filters...)...)
	if err != nil {
		return err
	}
	var failures []error
	for _, name := range names {
		query := url.Values{}
		if kind == "containers" {
			query = url.Values{"force": {"true"}, "v": {"true"}}
		}
		status, body, err := e.call(ctx, "remove", http.MethodDelete, "/"+kind+"/"+name, query, "", nil)
		if err == nil && status != http.StatusNoContent && status != http.StatusNotFound {
			err = unexpected("remove", status, body)
		}
		if err != nil {
			failures = append(failures, err)
		}
	}
	return errors.Join(failures...)
}

// removeServices removes the containers of the services of a run.
func (e *Executor) removeServices(ctx context.Context, id domain.RunID) error {
	e.stopStack(id)
	return e.removeAll(ctx, id, "containers", serviceLabel)
}

// removeLeftovers removes what a run still holds: its containers, then its volumes and its network.
func (e *Executor) removeLeftovers(ctx context.Context, id domain.RunID) error {
	e.stopStack(id)
	return errors.Join(e.removeAll(ctx, id, "containers"), e.removeAll(ctx, id, "volumes"), e.removeAll(ctx, id, "networks"))
}

// Leftovers lists the runs that still hold containers, volumes or a network on the engine, sorted.
func (e *Executor) Leftovers(ctx context.Context) ([]domain.RunID, error) {
	var runs []domain.RunID
	for _, kind := range []string{"containers", "volumes", "networks"} {
		_, labels, err := e.labelled(ctx, kind, runLabel)
		if err != nil {
			return nil, err
		}
		for _, l := range labels {
			if run := domain.RunID(l[runLabel]); run != "" && !slices.Contains(runs, run) {
				runs = append(runs, run)
			}
		}
	}
	slices.Sort(runs)
	return runs, nil
}
