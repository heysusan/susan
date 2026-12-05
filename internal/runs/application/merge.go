package application

import (
	"context"
	"errors"
	"sort"
	"sync"
	"time"

	"github.com/gplanchat/susan/internal/runs/domain"
)

// statusRank orders the statuses by how far a run has gone: a source that saw it end knows more than one that saw it run.
func statusRank(s domain.RunStatus) int {
	switch s {
	case domain.RunPending:
		return 0
	case domain.RunRunning:
		return 1
	case domain.RunUnknown: // a trace saw it end: less than a source that knows how
		return 2
	default: // completed, failed, cancelled, lost
		return 3
	}
}

func stepRank(s domain.StepStatus) int {
	switch s {
	case domain.StepPending:
		return 0
	case domain.StepRunning:
		return 1
	case domain.StepUnknown:
		return 2
	default: // completed, failed
		return 3
	}
}

// MergeSnapshots combines what several sources report of the same run. The result depends on the sources and on
// their priority (their position: the first is the most trusted), never on the order the reports arrived in:
//   - a field one source leaves empty is taken from the next one that has it, so the first source that knows the
//     project, the workflow or a time names it;
//   - the status is the furthest along; between two equally far, the most trusted source wins;
//   - a step is taken from the source that has gone furthest on it, the most trusted winning a tie, and its
//     times fall back on any source that has them, those a trace gave (ExactTimes) replacing the deduced ones;
//     steps keep the order of the first source that lists them.
func MergeSnapshots(snaps ...domain.Snapshot) domain.Snapshot {
	if len(snaps) == 0 {
		return domain.Snapshot{}
	}
	out := snaps[0]
	out.Steps = nil
	for _, s := range snaps {
		if out.Workflow == "" {
			out.Workflow = s.Workflow
		}
		if out.Project == "" {
			out.Project = s.Project
		}
		out.FromOperator = out.FromOperator || s.FromOperator // ponytail: an id two sources report is not expected to mix an operator and a server
		if out.ParentID == "" {
			out.ParentID = s.ParentID
		}
		out.ExactTimes = out.ExactTimes || s.ExactTimes
		if len(out.Warnings) == 0 {
			out.Warnings = s.Warnings
		}
		if out.Failure == nil {
			out.Failure = s.Failure
		}
		if out.ExitCode == nil {
			out.ExitCode = s.ExitCode
		}
		if out.Usage == nil {
			out.Usage = s.Usage
		}
		if len(out.LostMessages) == 0 {
			out.LostMessages = s.LostMessages
		}
		if out.RequestedAt.IsZero() {
			out.RequestedAt = s.RequestedAt
		}
		if out.Resumes == nil {
			out.Resumes = s.Resumes
		}
		if out.Push == nil {
			out.Push = s.Push
		}
		if statusRank(s.Status) > statusRank(out.Status) {
			out.Status = s.Status
		}
	}
	out.StartedAt, out.FinishedAt = time.Time{}, time.Time{}
	for _, s := range exactFirst(snaps) {
		if out.StartedAt = s.StartedAt; !out.StartedAt.IsZero() {
			break
		}
	}
	if out.Status.IsTerminal() {
		for _, s := range exactFirst(snaps) {
			if s.ExactTimes && !s.FinishedAt.IsZero() {
				out.FinishedAt = s.FinishedAt
				break
			}
			if s.ExactTimes {
				continue
			}
			if s.Status == out.Status && !s.FinishedAt.IsZero() {
				out.FinishedAt = s.FinishedAt
				break
			}
		}
		if out.FinishedAt.IsZero() {
			for _, s := range snaps {
				if !s.FinishedAt.IsZero() {
					out.FinishedAt = s.FinishedAt
					break
				}
			}
		}
	} else {
		out.FinishedAt = time.Time{}
	}
	out.Steps = mergeSteps(snaps)
	return out
}

// exactFirst puts the sources whose times come from a trace before the others, keeping the priority inside each group.
func exactFirst(snaps []domain.Snapshot) []domain.Snapshot {
	out := make([]domain.Snapshot, 0, len(snaps))
	for _, exact := range []bool{true, false} {
		for _, s := range snaps {
			if s.ExactTimes == exact {
				out = append(out, s)
			}
		}
	}
	return out
}

func mergeSteps(snaps []domain.Snapshot) []domain.Step {
	var order []string
	byName := map[string]domain.Step{}
	exact := map[string]domain.Step{} // the times a trace gave, the first trace winning
	for _, s := range snaps {
		for _, step := range s.Steps {
			if s.ExactTimes {
				e := exact[step.Name]
				e.StartedAt, e.FinishedAt = firstNonZero(e.StartedAt, step.StartedAt), firstNonZero(e.FinishedAt, step.FinishedAt)
				exact[step.Name] = e
			}
			current, seen := byName[step.Name]
			if seen && step.Output == "" {
				step.Output = current.Output // the output a source gave stays when another one reports the step without it
			} else if seen && current.Output == "" {
				current.Output = step.Output
			}
			if !seen {
				order = append(order, step.Name)
				byName[step.Name] = step
				continue
			}
			if stepRank(step.Status) > stepRank(current.Status) {
				step.StartedAt, step.FinishedAt = firstNonZero(step.StartedAt, current.StartedAt), firstNonZero(step.FinishedAt, current.FinishedAt)
				byName[step.Name] = step
				continue
			}
			current.StartedAt, current.FinishedAt = firstNonZero(current.StartedAt, step.StartedAt), firstNonZero(current.FinishedAt, step.FinishedAt)
			byName[step.Name] = current
		}
	}
	steps := make([]domain.Step, 0, len(order))
	for _, name := range order {
		step := byName[name]
		if e, ok := exact[name]; ok {
			step.StartedAt, step.FinishedAt = firstNonZero(e.StartedAt, step.StartedAt), firstNonZero(e.FinishedAt, step.FinishedAt)
		}
		steps = append(steps, step)
	}
	return steps
}

func firstNonZero[T interface{ IsZero() bool }](a, b T) T {
	if !a.IsZero() {
		return a
	}
	return b
}

// SourceState is what the dashboard knows of one source: it answered at the last read, it did not, or it is not
// configured (a source left out on purpose is not a source in trouble).
type SourceState string

const (
	SourceAvailable   SourceState = "available"
	SourceUnavailable SourceState = "unavailable"
	SourceDisabled    SourceState = "disabled"
)

// SourceEntry is the state of one named source. LastSyncAt is the last read that succeeded, zero if none did.
type SourceEntry struct {
	Name       string
	State      SourceState
	LastSyncAt time.Time
}

type namedSource struct {
	RunSource
	name string
}

// Named gives a source the name under which MergedSource reports its state.
func Named(name string, source RunSource) RunSource {
	return namedSource{RunSource: source, name: name}
}

// MergedSource is a RunSource that reads several sources and merges what they report of the same run.
// It fails only when every source fails: a source that does not answer (a server that is stopped) leaves the others
// serving, and the runs already known stay. It keeps the state of each named source.
type MergedSource struct {
	sources  []RunSource
	disabled []string

	mu      sync.Mutex
	entries map[string]SourceEntry
}

// NewMergedSource keeps the priority of the sources in the order given: the first is the most trusted.
func NewMergedSource(sources ...RunSource) *MergedSource {
	return &MergedSource{sources: sources, entries: map[string]SourceEntry{}}
}

// WithDisabled lists sources that are not configured, so that their state reads "disabled" and not "unavailable".
func (m *MergedSource) WithDisabled(names ...string) *MergedSource {
	m.disabled = append(m.disabled, names...)
	return m
}

// Sources returns the state of each named source in priority order, then the disabled ones.
func (m *MergedSource) Sources() []SourceEntry {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []SourceEntry
	for _, source := range m.sources {
		if n, ok := source.(namedSource); ok {
			e, seen := m.entries[n.name]
			if !seen {
				e = SourceEntry{Name: n.name, State: SourceUnavailable}
			}
			out = append(out, e)
		}
	}
	for _, name := range m.disabled {
		out = append(out, SourceEntry{Name: name, State: SourceDisabled})
	}
	return out
}

func (m *MergedSource) record(source RunSource, err error) {
	n, ok := source.(namedSource)
	if !ok {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	e := m.entries[n.name]
	e.Name, e.State = n.name, SourceUnavailable
	if err == nil {
		e.State, e.LastSyncAt = SourceAvailable, time.Now()
	}
	m.entries[n.name] = e
}

func (m *MergedSource) Snapshots(ctx context.Context) ([]domain.Snapshot, error) {
	reports := make([][]domain.Snapshot, len(m.sources))
	var failures []error
	answered := 0
	for i, source := range m.sources {
		snaps, err := source.Snapshots(ctx)
		m.record(source, err)
		if err != nil {
			failures = append(failures, err)
			continue
		}
		answered++
		reports[i] = snaps
	}
	if answered == 0 && len(failures) > 0 {
		return nil, errors.Join(failures...)
	}
	byID := map[domain.RunID][]domain.Snapshot{}
	var ids []domain.RunID
	for _, snaps := range reports { // in priority order
		for _, s := range snaps {
			if _, seen := byID[s.ID]; !seen {
				ids = append(ids, s.ID)
			}
			byID[s.ID] = append(byID[s.ID], s)
		}
	}
	sort.SliceStable(ids, func(a, b int) bool { return ids[a] < ids[b] })
	out := make([]domain.Snapshot, 0, len(ids))
	for _, id := range ids {
		out = append(out, MergeSnapshots(byID[id]...))
	}
	return out, nil
}
