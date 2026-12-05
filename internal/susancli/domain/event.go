package domain

import (
	"encoding/json"
	"time"
)

// Event is one change of a run, a line of the stream of susan watch.
type Event struct {
	At       time.Time `json:"at"`
	RunID    string    `json:"run_id"`
	State    State     `json:"state"`
	Step     string    `json:"step,omitempty"`
	ExitCode *int      `json:"exit_code,omitempty"`
}

func (e Event) MarshalJSON() ([]byte, error) {
	type plain Event
	p := plain(e)
	p.At = p.At.UTC()
	return json.Marshal(p)
}

// Usage is the consumption of a project over a period, one group per model.
type Usage struct {
	Project string       `json:"project"`
	Since   time.Time    `json:"since"`
	Until   time.Time    `json:"until"`
	Groups  []UsageGroup `json:"groups"`
}

type UsageGroup struct {
	Model  string `json:"model"`
	Runs   int    `json:"runs"`
	Tokens Tokens `json:"tokens"`
}

func (u Usage) MarshalJSON() ([]byte, error) {
	type plain Usage
	p := plain(u)
	p.Since, p.Until = p.Since.UTC(), p.Until.UTC()
	if p.Groups == nil {
		p.Groups = []UsageGroup{}
	}
	return json.Marshal(p)
}
