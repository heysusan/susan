package application

import (
	"context"
	"strings"
	"time"

	"github.com/gplanchat/susan/internal/operator/domain"
)

// maxKeysPerRun bounds the memory of the event keys of one run. Past it the memory starts again, which at worst lets an old
// duplicate through: Run.Observe ignores it by its time.
const maxKeysPerRun = 4096

// stepEventEvery is the shortest time between two step events of the plugin that the operator applies for a run. The plugin
// posts every event of awf, and a burst of fast steps would otherwise cost a read and a write of the run in the Kubernetes API
// for each one. nexus-collector sends the same events from the state file and is not limited.
const stepEventEvery = time.Second

// PluginAbsentEvent is the type of the signal that nexus-collector sends when the plugin did not start in the pod.
const PluginAbsentEvent = "agent.plugin_absent"

// ChildRunEvent is the type of the link that nexus-collector reads in the state file between a sub-workflow and its caller.
const ChildRunEvent = "agent.child_run"

// PluginEvent is an event of the run that the plugin of the pod pushes. Key is its identity (run, type, step, attempt), the same
// whichever channel sends it; At orders the events of the run.
type PluginEvent struct {
	Key  string
	Type string
	Step string
	At   time.Time
	// Execution and Parent describe an agent.child_run link: the AWF execution and the one that called it.
	Execution, Parent string
}

// ReceiveEvent applies an event from the plugin once. It returns false for an event already received (same key) or one
// that arrives late, and true when it moved the current step of the run. A step event only counts while the run is active;
// the end of the run stays decided by the agent's result, so the workflow events change nothing here.
func (o *Operator) ReceiveEvent(ctx context.Context, id domain.RunID, ev PluginEvent) (bool, error) {
	stepEvent := strings.HasPrefix(ev.Type, "step.") && ev.Step != ""
	// An event that the limit drops is neither read from the run nor marked received: the equivalent event of nexus-collector
	// still applies. The check comes before the lock of the operator, which a slow write may hold.
	if stepEvent && o.stepLimited(id) {
		return false, nil
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	run, err := o.find(ctx, id)
	if err != nil {
		return false, err
	}
	if run.State().IsTerminal() {
		delete(o.keys, id)
		o.forgetStep(id)
		return false, nil
	}
	if o.markSeen(id, ev.Key) {
		return false, nil
	}
	if ev.Type == ChildRunEvent {
		// The relation belongs to the runs context, which lists AWF executions; the operator only accepts and traces it.
		o.log.Info("sub-workflow link reported by the agent", "run", id, "execution", ev.Execution, "parent", ev.Parent)
		return false, nil
	}
	if ev.Type == PluginAbsentEvent {
		return o.pluginAbsent(ctx, run)
	}
	if !stepEvent {
		return false, nil
	}
	if !run.Observe(ev.Step, ev.At) {
		return false, nil
	}
	if err := o.d.Runs.Save(ctx, run); err != nil {
		delete(o.keys[id], ev.Key) // not applied: the plugin or the agent sends it again
		return false, dep("runs", "save", err)
	}
	o.noteStep(id)
	return true, nil
}

// stepLimited tells whether a step event of the plugin was applied for this run less than stepEventEvery ago.
func (o *Operator) stepLimited(id domain.RunID) bool {
	o.stepMu.Lock()
	defer o.stepMu.Unlock()
	last, ok := o.stepApplied[id]
	return ok && o.d.Clock().Sub(last) < stepEventEvery
}

func (o *Operator) noteStep(id domain.RunID) {
	o.stepMu.Lock()
	defer o.stepMu.Unlock()
	if o.stepApplied == nil {
		o.stepApplied = map[domain.RunID]time.Time{}
	}
	o.stepApplied[id] = o.d.Clock()
}

func (o *Operator) forgetStep(id domain.RunID) {
	o.stepMu.Lock()
	defer o.stepMu.Unlock()
	delete(o.stepApplied, id)
}

// markSeen records the key and reports whether it was already there. An event without a key is never a duplicate.
func (o *Operator) markSeen(id domain.RunID, key string) bool {
	if key == "" {
		return false
	}
	if o.keys == nil {
		o.keys = map[domain.RunID]map[string]struct{}{}
	}
	seen := o.keys[id]
	if seen == nil || len(seen) >= maxKeysPerRun {
		seen = map[string]struct{}{}
		o.keys[id] = seen
	}
	if _, dup := seen[key]; dup {
		return true
	}
	seen[key] = struct{}{}
	return false
}

// pluginAbsent records the signal of the agent: the run goes on, with the events of nexus-collector only. Returns true when it is new.
func (o *Operator) pluginAbsent(ctx context.Context, run *domain.Run) (bool, error) {
	if !run.MarkPluginAbsent() {
		return false, nil
	}
	o.log.Warn("the dashboard plugin did not start in the pod of this run", "run", run.ID(), "project", run.Project())
	if err := o.d.Runs.Save(ctx, run); err != nil {
		return false, dep("runs", "save", err)
	}
	return true, nil
}
