package domain

import (
	"bytes"
	"encoding/json"
	"time"
)

type State string

const (
	Queued    State = "queued"
	Starting  State = "starting"
	Running   State = "running"
	Completed State = "completed"
	Failed    State = "failed"
	Cancelled State = "cancelled"
	Lost      State = "lost"
)

// Terminal tells that the run will not change any more.
func (s State) Terminal() bool {
	return s == Completed || s == Failed || s == Cancelled || s == Lost
}

func (s *State) UnmarshalJSON(data []byte) error {
	var raw string
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}
	switch v := State(raw); v {
	case Queued, Starting, Running, Completed, Failed, Cancelled, Lost:
		*s = v
		return nil
	}
	return &UnknownStateError{State: raw}
}

// Run is a run as the operator reports it. It reads and writes the shape of docs/susan/output.schema.json: what the
// operator sends is what susan prints. Inputs are names, never values.
type Run struct {
	ID            string     `json:"id"`
	Project       string     `json:"project"`
	Workflow      string     `json:"workflow"`
	State         State      `json:"state"`
	QueuePosition *int       `json:"queue_position"`
	ExitCode      *int       `json:"exit_code"`
	Inputs        []string   `json:"inputs"`
	CreatedAt     time.Time  `json:"created_at"`
	StartedAt     *time.Time `json:"started_at"`
	FinishedAt    *time.Time `json:"finished_at"`
	Usage         Tokens     `json:"usage"`
	// ponytail: passed through as the operator sent it; decode it when susan prints it.
	UsageByModel json.RawMessage `json:"usage_by_model,omitempty"`
	// ponytail: passed through as the operator sent it, null included; decode it when susan prints it.
	Reserved json.RawMessage `json:"reserved,omitempty"`
}

func (r Run) MarshalJSON() ([]byte, error) {
	type plain Run
	p := plain(r)
	if p.Inputs == nil {
		p.Inputs = []string{}
	}
	p.CreatedAt = p.CreatedAt.UTC()
	p.StartedAt, p.FinishedAt = utc(p.StartedAt), utc(p.FinishedAt)
	return json.Marshal(p)
}

func utc(t *time.Time) *time.Time {
	if t == nil {
		return nil
	}
	u := t.UTC()
	return &u
}

// Tokens is the consumption of a run. A nil Breakdown means the source gives only a total (AWF 0.11.0): nothing is
// invented.
type Tokens struct {
	Total     int
	Breakdown *Breakdown
}

type Breakdown struct {
	Input  int `json:"input"`
	Output int `json:"output"`
	Cache  int `json:"cache"`
}

func (t Tokens) MarshalJSON() ([]byte, error) {
	var breakdown any = "unknown"
	if t.Breakdown != nil {
		breakdown = t.Breakdown
	}
	return json.Marshal(struct {
		Total     int `json:"total"`
		Breakdown any `json:"breakdown"`
	}{t.Total, breakdown})
}

func (t *Tokens) UnmarshalJSON(data []byte) error {
	var wire struct {
		Total     int             `json:"total"`
		Breakdown json.RawMessage `json:"breakdown"`
	}
	if err := json.Unmarshal(data, &wire); err != nil {
		return err
	}
	t.Total, t.Breakdown = wire.Total, nil
	if raw := bytes.TrimSpace(wire.Breakdown); len(raw) > 0 && raw[0] == '{' {
		t.Breakdown = new(Breakdown)
		return json.Unmarshal(raw, t.Breakdown)
	}
	return nil
}
