package main

import (
	"strconv"
	"time"

	"github.com/awf-project/cli/pkg/plugin/sdk"
)

// Message is what the control plane receives for an event of the run. It is built from an explicit list of metadata keys, so
// the command of a step, the payload and any other metadata never leave the pod.
type Message struct {
	Key       string    `json:"key"`                 // identity of the event: run, type, step and attempt, the same whichever channel sends it
	Seq       uint64    `json:"seq"`                 // rank in this plugin process, to order the events of the run
	RunID     string    `json:"run_id"`              // the run of the operator (NEXUS_AGENT_RUN_ID) when set, else workflow_id of AWF
	Execution string    `json:"execution,omitempty"` // workflow_id of AWF, when RunID is the run of the operator
	Workflow  string    `json:"workflow"`            // workflow_name
	Step      string    `json:"step,omitempty"`
	Type      string    `json:"type"` // for example step.completed, workflow.completed
	Error     string    `json:"error,omitempty"`
	Attempt   int       `json:"attempt,omitempty"`
	At        time.Time `json:"at"`
}

// newMessage returns false for an event that names no run: nothing to attach it to. operatorRun is the run of the operator that
// launched awf (empty outside a pod): the token of the run, the key and the endpoints speak of that run, not of the AWF execution.
func newMessage(ev sdk.Event, seq uint64, operatorRun string) (Message, bool) {
	m := Message{
		Seq: seq, RunID: ev.Metadata["workflow_id"], Workflow: ev.Metadata["workflow_name"], Step: ev.Metadata["step_name"],
		Type: ev.Type, Error: ev.Metadata["error"], At: ev.Timestamp,
	}
	if m.RunID == "" {
		return m, false
	}
	if operatorRun != "" {
		m.Execution, m.RunID = m.RunID, operatorRun
	}
	m.Attempt, _ = strconv.Atoi(ev.Metadata["attempt"]) // absent or malformed: attempt 0 (an unparsable attempt is not worth losing the event)
	m.Key = m.RunID + "/" + m.Type + "/" + m.Step + "/" + strconv.Itoa(m.Attempt)
	return m, true
}
