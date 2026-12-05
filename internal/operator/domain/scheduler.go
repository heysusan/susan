package domain

import "sort"

// Limits bound the runs that hold a slot (starting or running): across all projects, and per project.
type Limits struct {
	Global            int
	DefaultPerProject int
	PerProject        map[ProjectID]int
}

func (l Limits) forProject(p ProjectID) int {
	if n, ok := l.PerProject[p]; ok {
		return n
	}
	return l.DefaultPerProject
}

// older orders queued runs: by request time, then by id so that equal times give a stable answer.
func older(a, b *Run) bool {
	if !a.requestedAt.Equal(b.requestedAt) {
		return a.requestedAt.Before(b.requestedAt)
	}
	return a.id < b.id
}

// Plan says which queued runs start now, in the order they take their slot. It changes nothing.
//
// Within a project, runs start in the order they were requested. When several projects wait for a slot, the slot
// goes to the one with the fewest runs holding one, so a project that queues a lot cannot keep another from starting.
func Plan(runs []*Run, limits Limits) []RunID {
	held := map[ProjectID]int{}
	queues := map[ProjectID][]*Run{}
	total := 0
	for _, r := range runs {
		switch {
		case r.state.IsActive():
			held[r.project]++
			total++
		case r.state == Queued:
			queues[r.project] = append(queues[r.project], r)
		}
	}
	for _, q := range queues {
		sort.Slice(q, func(i, j int) bool { return older(q[i], q[j]) })
	}

	var admitted []RunID
	for total < limits.Global {
		var best ProjectID
		var head *Run
		for project, q := range queues {
			if len(q) == 0 || held[project] >= limits.forProject(project) {
				continue
			}
			if head == nil || held[project] < held[best] || (held[project] == held[best] && older(q[0], head)) {
				best, head = project, q[0]
			}
		}
		if head == nil {
			break
		}
		queues[best] = queues[best][1:]
		held[best]++
		total++
		admitted = append(admitted, head.id)
	}
	return admitted
}

// QueuePositions gives the rank (from 1) of each queued run in the queue of its project.
func QueuePositions(runs []*Run) map[RunID]int {
	queues := map[ProjectID][]*Run{}
	for _, r := range runs {
		if r.state == Queued {
			queues[r.project] = append(queues[r.project], r)
		}
	}
	positions := map[RunID]int{}
	for _, q := range queues {
		sort.Slice(q, func(i, j int) bool { return older(q[i], q[j]) })
		for i, r := range q {
			positions[r.id] = i + 1
		}
	}
	return positions
}
