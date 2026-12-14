package httpapi

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"

	"github.com/gplanchat/susan/internal/operator/application"
	"github.com/gplanchat/susan/internal/operator/domain"
)

type capReadingJSON struct {
	Spent     uint64  `json:"spent"`
	Cap       *uint64 `json:"cap"`
	Remaining int64   `json:"remaining"`
	Share     int     `json:"share"`
	State     string  `json:"state"`
}

type capChangeJSON struct {
	At     string  `json:"at"`
	Author string  `json:"author"`
	Kind   string  `json:"kind"`
	Old    *uint64 `json:"old"`
	New    *uint64 `json:"new"`
}

type budgetJSON struct {
	Project       string          `json:"project"`
	MonthEnd      string          `json:"month_end"`
	Tokens        capReadingJSON  `json:"tokens"`
	Euros         capReadingJSON  `json:"euros"`
	CancelledRuns []string        `json:"cancelled_runs"`
	History       []capChangeJSON `json:"history"`
}

type budgetEntryJSON struct {
	Project string      `json:"project"`
	Reading *budgetJSON `json:"reading,omitempty"`
	Error   *problem    `json:"error,omitempty"`
}

// capsUpdate is the body of a change of the caps: null or absent unsets a cap; euros are micros.
type capsUpdate struct {
	Tokens *uint64        `json:"tokens"`
	Euros  *domain.Micros `json:"euros_micros"`
	Author string         `json:"author"`
}

func capReading(c domain.CapReading) capReadingJSON {
	return capReadingJSON{Spent: c.Spent, Cap: c.Cap, Remaining: c.Remaining, Share: c.Share, State: string(c.State)}
}

func budgetOf(v application.BudgetView) budgetJSON {
	out := budgetJSON{
		Project: string(v.Project), MonthEnd: stamp(v.Reading.Month.End()),
		Tokens: capReading(v.Reading.Tokens), Euros: capReading(v.Reading.Euros),
		CancelledRuns: make([]string, 0, len(v.Cancelled)), History: make([]capChangeJSON, 0, len(v.History)),
	}
	for _, id := range v.Cancelled {
		out.CancelledRuns = append(out.CancelledRuns, string(id))
	}
	for _, c := range v.History {
		out.History = append(out.History, capChangeJSON{At: stamp(c.At), Author: c.Author, Kind: string(c.Kind), Old: c.Old, New: c.New})
	}
	return out
}

func (h *handler) budgets(w http.ResponseWriter, r *http.Request) {
	entries, err := h.op.Budgets(r.Context())
	if err != nil {
		h.fail(w, err)
		return
	}
	out := make([]budgetEntryJSON, 0, len(entries))
	for _, e := range entries {
		entry := budgetEntryJSON{Project: string(e.Project)}
		if e.Err != nil {
			_, p := h.problemOf(e.Err)
			entry.Error = &p
		} else {
			b := budgetOf(*e.View)
			entry.Reading = &b
		}
		out = append(out, entry)
	}
	h.write(w, http.StatusOK, map[string]any{"budgets": out})
}

func (h *handler) budget(w http.ResponseWriter, r *http.Request) {
	v, err := h.op.Budget(r.Context(), domain.ProjectID(r.PathValue("name")))
	if err != nil {
		h.fail(w, err)
		return
	}
	h.write(w, http.StatusOK, budgetOf(v))
}

func (h *handler) setCaps(w http.ResponseWriter, r *http.Request) {
	var body capsUpdate
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxBody))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&body); err != nil {
		h.fail(w, &badBodyError{})
		return
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		h.fail(w, &badBodyError{})
		return
	}
	v, err := h.op.SetCaps(r.Context(), domain.ProjectID(r.PathValue("name")), domain.Caps{Tokens: body.Tokens, Euros: body.Euros}, body.Author)
	if err != nil {
		h.fail(w, err)
		return
	}
	h.write(w, http.StatusOK, budgetOf(v))
}

const nbsp = " "

// grouped writes n in groups of three digits separated by a no-break space: 1 200 000.
func grouped(n uint64) string {
	s := strconv.FormatUint(n, 10)
	out := ""
	for len(s) > 3 {
		out = nbsp + s[len(s)-3:] + out
		s = s[:len(s)-3]
	}
	return s + out
}

// euros writes micros of a euro with two decimals, rounded to the cent: 1 250,00 €.
func euros(micros uint64) string {
	cents := (micros + 5_000) / 10_000
	return fmt.Sprintf("%s,%02d%s€", grouped(cents/100), cents%100, nbsp)
}

func budgetAmount(kind domain.CapKind, n uint64) string {
	if kind == domain.CapEuros {
		return euros(n)
	}
	return grouped(n) + " jetons"
}
