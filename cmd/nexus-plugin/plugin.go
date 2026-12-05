package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/awf-project/cli/pkg/plugin/sdk"

	"github.com/gplanchat/susan/internal/agent/application"
	"github.com/gplanchat/susan/internal/agent/infrastructure/recipient"
	"github.com/gplanchat/susan/internal/agentproto/mtls"
)

// Dashboard is the plugin: it subscribes to the lifecycle events of the workflow and of its steps and hands each one to the
// sender.
type Dashboard struct {
	sdk.BasePlugin
	sender    Sender
	seq       atomic.Uint64
	runID     atomic.Value // workflow_id seen on the first event, for operations that do not name the run
	stopWatch func()
	// operatorRun is the run of the operator (NEXUS_AGENT_RUN_ID), which the control plane and the run token know. AWF's own
	// execution id is another thing: awf resume, and the state file, use it.
	operatorRun string
	dispatch    *Dispatcher
	startOnce   sync.Once
	name        atomic.Value // workflow_name seen on workflow.started: AWF leaves it out of the step events
}

func (p *Dashboard) Patterns() []string { return []string{"workflow.*", "step.*"} }

// Init reads the settings of nexus-agent, which awf hands down with the rest of its environment: the plugin speaks to the
// same recipient. NEXUS_AGENT_SOCKET is the socket of nexus-collector in the pod; NEXUS_AGENT_ENDPOINT is the address of
// nexus-operator, with NEXUS_AGENT_TOKEN and the TLS identity. Without either the plugin loads and stays silent:
// nexus-agent still reports the run from the state file, and ask fails with a cause that names the setting.
func (p *Dashboard) Init(_ context.Context, _ map[string]any) error {
	if p.stopWatch == nil {
		p.stopWatch = watchParent(orphanCheckInterval, os.Getppid, exitOrphaned)
	}
	writeMarker(os.Getenv("NEXUS_AGENT_PLUGIN_MARKER"))
	if p.operatorRun == "" {
		p.operatorRun = os.Getenv("NEXUS_AGENT_RUN_ID")
	}
	if p.sender != nil {
		return nil // injected by a test
	}
	to, err := recipientFrom(os.Getenv)
	if err != nil {
		fmt.Fprintln(os.Stderr, "nexus-plugin:", err, errors.Unwrap(err))
		return nil
	}
	if to == nil {
		fmt.Fprintln(os.Stderr, "nexus-plugin: neither NEXUS_AGENT_SOCKET nor NEXUS_AGENT_ENDPOINT is set, nothing is sent")
		return nil
	}
	p.sender = newProtocolSender(p.operatorRun, os.Getenv("NEXUS_AGENT_TOKEN"), to)
	return nil
}

// recipientFrom builds the recipient that the environment names, nil when it names none.
func recipientFrom(getenv func(string) string) (application.Recipient, error) {
	if socket := getenv("NEXUS_AGENT_SOCKET"); socket != "" {
		return recipient.Socket(socket).AsPlugin(), nil
	}
	endpoint := getenv("NEXUS_AGENT_ENDPOINT")
	if endpoint == "" {
		return nil, nil
	}
	if getenv("NEXUS_AGENT_TLS_CERT") == "" && getenv("NEXUS_AGENT_TLS_KEY") == "" && getenv("NEXUS_AGENT_TLS_CA") == "" {
		return recipient.OperatorInClear(endpoint).AsPlugin(), nil // moteur docker sous Docker Compose
	}
	config, err := mtls.LoadTLS(getenv("NEXUS_AGENT_TLS_CERT"), getenv("NEXUS_AGENT_TLS_KEY"), getenv("NEXUS_AGENT_TLS_CA"))
	if err != nil {
		return nil, &SendError{Op: "load the TLS identity", Err: err}
	}
	return recipient.Operator(endpoint, config).AsPlugin(), nil
}

func (p *Dashboard) HandleEvent(ctx context.Context, ev sdk.Event) ([]sdk.Event, error) { //nolint:gocritic // signature fixed by the SDK
	if p.sender == nil {
		return nil, nil
	}
	m, ok := newMessage(ev, p.seq.Add(1), p.operatorRun)
	if !ok {
		return nil, nil
	}
	p.runID.CompareAndSwap(nil, m.RunID)
	if m.Workflow != "" {
		p.name.CompareAndSwap(nil, m.Workflow)
	} else if n, ok := p.name.Load().(string); ok {
		m.Workflow = n
	}
	p.startOnce.Do(func() { p.dispatch = newDispatcher(p.sender, queueSize) })
	if !p.dispatch.Enqueue(m) {
		fmt.Fprintln(os.Stderr, "nexus-plugin: queue full, event dropped (nexus-agent catches it up)")
	}
	return nil, nil
}

func (p *Dashboard) Operations() []string { return []string{"ask", "report"} }

// HandleOperation runs ask and report. A failure comes back as an error so that the workflow routes it to its error state.
func (p *Dashboard) HandleOperation(ctx context.Context, name string, in map[string]any) (*sdk.OperationResult, error) {
	if p.sender == nil {
		return nil, &NotConfiguredError{}
	}
	run := sdk.GetStringDefault(in, "run_id", "")
	if run == "" {
		run = p.operatorRun
	}
	if run == "" {
		run, _ = p.runID.Load().(string)
	}
	if run == "" {
		return nil, &MissingInputError{Operation: name, Input: "run_id"}
	}
	switch name {
	case "ask":
		return p.ask(ctx, run, in)
	case "report":
		return p.report(ctx, run, in)
	}
	return nil, &UnknownOperationError{Operation: name}
}

func (p *Dashboard) ask(ctx context.Context, run string, in map[string]any) (*sdk.OperationResult, error) {
	m := AskMessage{
		RunID: run, Kind: sdk.GetStringDefault(in, "kind", ""), Question: sdk.GetStringDefault(in, "question", ""),
		Recommended: sdk.GetStringDefault(in, "recommended", ""), ResumeStep: sdk.GetStringDefault(in, "resume_step", ""),
	}
	for _, field := range []struct{ name, value string }{{"kind", m.Kind}, {"question", m.Question}, {"resume_step", m.ResumeStep}} {
		if strings.TrimSpace(field.value) == "" {
			return nil, &MissingInputError{Operation: "ask", Input: field.name}
		}
	}
	m.QuestionID = sdk.GetStringDefault(in, "question_id", m.ResumeStep)
	if options := sdk.GetStringDefault(in, "options", ""); options != "" {
		m.Options = strings.Split(options, ",")
	}
	if err := p.sender.Ask(ctx, m); err != nil {
		return nil, err
	}
	return sdk.NewSuccessResult("asked", map[string]any{"asked": true, "question_id": m.QuestionID}), nil
}

func (p *Dashboard) report(ctx context.Context, run string, in map[string]any) (*sdk.OperationResult, error) {
	step := sdk.GetStringDefault(in, "step", "")
	if step == "" {
		return nil, &MissingInputError{Operation: "report", Input: "step"}
	}
	m := UsageMessage{
		RunID: run, Step: step, Provider: sdk.GetStringDefault(in, "provider", ""), Model: sdk.GetStringDefault(in, "model", ""),
		TotalTokens: atoi(in, "total_tokens"), InputTokens: atoi(in, "input_tokens"), OutputTokens: atoi(in, "output_tokens"),
	}
	if err := p.sender.Report(ctx, m); err != nil {
		return nil, err
	}
	return sdk.NewSuccessResult("reported", map[string]any{"reported": true}), nil
}

// atoi reads an input that the workflow interpolates as text; an absent or malformed number is 0.
func atoi(in map[string]any, key string) int {
	n, _ := strconv.Atoi(strings.TrimSpace(sdk.GetStringDefault(in, key, "")))
	return n
}

// Shutdown stops the watch of the parent process and flushes the queue of events.
func (p *Dashboard) Shutdown(_ context.Context) error {
	if p.stopWatch != nil {
		p.stopWatch()
	}
	if p.dispatch != nil && !p.dispatch.Close(flushTimeout) {
		fmt.Fprintln(os.Stderr, "nexus-plugin: events still queued at shutdown, nexus-agent catches them up")
	}
	return nil
}

// flushTimeout is how long Shutdown waits to send the last events.
const flushTimeout = 3 * time.Second
