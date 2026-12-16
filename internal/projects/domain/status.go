package domain

// Status is where an item stands. Nobody writes it: ComputeStatus deduces it from what the control plane knows.
type Status string

const (
	Backlog        Status = "backlog"
	Ready          Status = "ready"
	InProgress     Status = "in-progress"
	AwaitingAnswer Status = "awaiting-answer"
	InReview       Status = "in-review"
	Done           Status = "done"
)

// Statuses lists every status, in the order of the workflow of an item.
var Statuses = []Status{Backlog, Ready, InProgress, AwaitingAnswer, InReview, Done}

// Evidence is what the control plane knows of an item when it computes the status. The caller reads it from the change,
// the runs, the requests and the forge; the domain only combines it.
type Evidence struct {
	Confirmed        bool     // you confirmed the item: the only status you set yourself (backlog to ready)
	Started          bool     // a run of the item was admitted; it stays true after the run ended
	OpenRequests     int      // requests waiting for an answer
	PROpen           bool     // a pull request of the item is open
	PRMerged         bool     // the pull request of the item was merged
	BranchMerged     bool     // the build branch of the item is in the default branch, merged without a pull request
	Verified         bool     // a verified commit of the branch of the newest merge waits for its advance, or is verified again after main moved
	Closed           bool     // you closed the item; only a Spike reads it
	StoppedForBudget bool     // the last run of the item, drafting runs excepted, was cancelled with the cause budget
	Tasks            []Status // statuses of the Tasks of an Epic; only an Epic reads it
	Blockers         []Status // statuses of the items this one is blocked by
}

// Computed is the status of an item and whether it waits for another item.
type Computed struct {
	Status           Status
	Blocked          bool // a blocking item has not ended: lifted when it does, unlike a request that you answer
	StoppedForBudget bool // the mark of the evidence, passed on to the item read; the status ignores it
}

// ComputeStatus deduces the status from the evidence. Blocked is raised by any blocker that is not done, for every type.
//   - Task, Sub-task and Bug: the furthest of merged, request open, pull request open, run started, confirmed. A merge
//     ends the item, through its pull request or of its build branch without one; an open request comes before an open
//     pull request, because it is what waits for you. A verified branch reads as an open pull request.
//   - Spike: no pull request. Done only when you close it; an open request still waits for you.
//   - Epic: deduced from its Tasks alone, done when all ended, in-progress once one began.
func ComputeStatus(item *Item, e Evidence) Computed {
	c := Computed{Blocked: blocked(e.Blockers), StoppedForBudget: e.StoppedForBudget}
	switch item.Type() {
	case Epic:
		c.Status = epicStatus(e.Tasks)
	case Spike:
		c.Status = workStatus(e, e.Closed && e.OpenRequests == 0, false)
	default:
		c.Status = workStatus(e, e.PRMerged || e.BranchMerged, e.PROpen || e.Verified)
	}
	return c
}

func workStatus(e Evidence, ended, prOpen bool) Status {
	switch {
	case ended:
		return Done
	case e.OpenRequests > 0:
		return AwaitingAnswer
	case prOpen:
		return InReview
	case e.Started:
		return InProgress
	case e.Confirmed:
		return Ready
	}
	return Backlog
}

func blocked(blockers []Status) bool {
	for _, s := range blockers {
		if s != Done {
			return true
		}
	}
	return false
}

func epicStatus(tasks []Status) Status {
	if len(tasks) == 0 {
		return Backlog
	}
	began, ended := false, 0
	for _, s := range tasks {
		switch s {
		case InProgress, AwaitingAnswer, InReview:
			began = true
		case Done:
			began = true
			ended++
		}
	}
	switch {
	case ended == len(tasks):
		return Done
	case began:
		return InProgress
	}
	return Backlog
}
