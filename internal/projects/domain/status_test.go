package domain_test

import (
	"slices"
	"testing"

	"github.com/gplanchat/susan/internal/projects/domain"
)

func itemOf(t *testing.T, typ domain.ItemType) *domain.Item {
	t.Helper()
	s := spec()
	s.Type, s.Parent, s.BlockedBy = typ, "", nil
	item, err := domain.NewItem(s)
	if err != nil {
		t.Fatal(err)
	}
	return item
}

func TestAWorkItemTakesTheFurthestStatusTheEvidenceShows(t *testing.T) {
	for _, typ := range []domain.ItemType{domain.Task, domain.SubTask, domain.Bug} {
		for name, c := range map[string]struct {
			evidence domain.Evidence
			want     domain.Status
		}{
			"nothing":                                    {domain.Evidence{}, domain.Backlog},
			"confirmed":                                  {domain.Evidence{Confirmed: true}, domain.Ready},
			"run started, then ended or active":          {domain.Evidence{Confirmed: true, Started: true}, domain.InProgress},
			"open request":                               {domain.Evidence{Confirmed: true, Started: true, OpenRequests: 1}, domain.AwaitingAnswer},
			"two open requests":                          {domain.Evidence{Started: true, OpenRequests: 2}, domain.AwaitingAnswer},
			"open pull request":                          {domain.Evidence{Started: true, PROpen: true}, domain.InReview},
			"request before open pull request":           {domain.Evidence{Started: true, PROpen: true, OpenRequests: 1}, domain.AwaitingAnswer},
			"merged pull request":                        {domain.Evidence{Started: true, PRMerged: true}, domain.Done},
			"merge before open request":                  {domain.Evidence{Started: true, PRMerged: true, OpenRequests: 1}, domain.Done},
			"build branch merged without pull request":   {domain.Evidence{Started: true, BranchMerged: true}, domain.Done},
			"verified branch":                            {domain.Evidence{Started: true, Verified: true}, domain.InReview},
			"verified drafting branch of a backlog item": {domain.Evidence{Verified: true}, domain.InReview},
			"request before verified branch":             {domain.Evidence{Started: true, Verified: true, OpenRequests: 1}, domain.AwaitingAnswer},
			"merge before verified branch":               {domain.Evidence{Started: true, Verified: true, PRMerged: true}, domain.Done},
		} {
			got := domain.ComputeStatus(itemOf(t, typ), c.evidence)
			if got.Status != c.want {
				t.Errorf("%s, %s: got %s, want %s", typ, name, got.Status, c.want)
			}
		}
	}
}

func TestASpikeHasNoPRAndEndsOnlyWhenYouCloseIt(t *testing.T) {
	spike := itemOf(t, domain.Spike)
	for name, c := range map[string]struct {
		evidence domain.Evidence
		want     domain.Status
	}{
		"confirmed":                   {domain.Evidence{Confirmed: true}, domain.Ready},
		"run ended":                   {domain.Evidence{Confirmed: true, Started: true}, domain.InProgress},
		"merged pull request ignored": {domain.Evidence{Started: true, PRMerged: true}, domain.InProgress},
		"merged branch ignored":       {domain.Evidence{Started: true, BranchMerged: true}, domain.InProgress},
		"open pull request ignored":   {domain.Evidence{Started: true, PROpen: true}, domain.InProgress},
		"open request":                {domain.Evidence{Started: true, OpenRequests: 1}, domain.AwaitingAnswer},
		"closed":                      {domain.Evidence{Started: true, Closed: true}, domain.Done},
		"closed, open request":        {domain.Evidence{Started: true, Closed: true, OpenRequests: 1}, domain.AwaitingAnswer},
	} {
		if got := domain.ComputeStatus(spike, c.evidence); got.Status != c.want {
			t.Errorf("%s: got %s, want %s", name, got.Status, c.want)
		}
	}
}

func TestAWorkItemIgnoresTheClosureOfASpike(t *testing.T) {
	got := domain.ComputeStatus(itemOf(t, domain.Task), domain.Evidence{Started: true, Closed: true})

	if got.Status != domain.InProgress {
		t.Fatalf("status: %s", got.Status)
	}
}

func TestAnEpicIsDeducedFromItsTasksAlone(t *testing.T) {
	epic := itemOf(t, domain.Epic)
	for name, c := range map[string]struct {
		tasks []domain.Status
		want  domain.Status
	}{
		"no Task":           {nil, domain.Backlog},
		"Tasks to do":       {[]domain.Status{domain.Backlog, domain.Ready}, domain.Backlog},
		"a Task started":    {[]domain.Status{domain.Ready, domain.InProgress}, domain.InProgress},
		"a Task in review":  {[]domain.Status{domain.Backlog, domain.InReview}, domain.InProgress},
		"a Task that waits": {[]domain.Status{domain.AwaitingAnswer, domain.Backlog}, domain.InProgress},
		"a Task done":       {[]domain.Status{domain.Done, domain.Backlog}, domain.InProgress},
		"all done":          {[]domain.Status{domain.Done, domain.Done}, domain.Done},
	} {
		got := domain.ComputeStatus(epic, domain.Evidence{Tasks: c.tasks, Confirmed: true, Started: true, PRMerged: true})
		if got.Status != c.want {
			t.Errorf("%s: got %s, want %s", name, got.Status, c.want)
		}
	}
}

func TestBlockedIsAnIndicatorRaisedByAnOpenBlockerAndLiftedWhenItEnds(t *testing.T) {
	task := itemOf(t, domain.Task)
	for name, c := range map[string]struct {
		blockers []domain.Status
		want     bool
	}{
		"no link":            {nil, false},
		"an open blocker":    {[]domain.Status{domain.Done, domain.InProgress}, true},
		"blocker in backlog": {[]domain.Status{domain.Backlog}, true},
		"all blockers done":  {[]domain.Status{domain.Done, domain.Done}, false},
	} {
		got := domain.ComputeStatus(task, domain.Evidence{Confirmed: true, Blockers: c.blockers})
		if got.Blocked != c.want {
			t.Errorf("%s: got %v, want %v", name, got.Blocked, c.want)
		}
		if got.Status != domain.Ready {
			t.Errorf("%s: blocking does not change the status, got %s", name, got.Status)
		}
	}
}

func TestEveryTypeCanBeBlocked(t *testing.T) {
	for _, typ := range []domain.ItemType{domain.Epic, domain.Task, domain.SubTask, domain.Bug, domain.Spike} {
		if got := domain.ComputeStatus(itemOf(t, typ), domain.Evidence{Blockers: []domain.Status{domain.InProgress}}); !got.Blocked {
			t.Errorf("%s: not blocked", typ)
		}
	}
}

func TestStatusStoppedForBudget(t *testing.T) {
	for _, c := range []struct {
		name     string
		evidence domain.Evidence
		want     domain.Status
	}{
		{"run of a confirmed item stopped for budget", domain.Evidence{Confirmed: true, StoppedForBudget: true}, domain.Ready},
		{"run of an item not confirmed stopped for budget", domain.Evidence{StoppedForBudget: true}, domain.Backlog},
		{"earlier run that started", domain.Evidence{Confirmed: true, Started: true, StoppedForBudget: true}, domain.InProgress},
	} {
		t.Run(c.name, func(t *testing.T) {
			got := domain.ComputeStatus(itemOf(t, domain.Task), c.evidence)
			if got.Status != c.want {
				t.Errorf("status: got %s, want %s", got.Status, c.want)
			}
			if !got.StoppedForBudget {
				t.Error("StoppedForBudget: got false, want true")
			}
		})
	}
}

func TestStatusValues(t *testing.T) {
	for want, got := range map[string]domain.Status{
		"backlog":         domain.Backlog,
		"ready":           domain.Ready,
		"in-progress":     domain.InProgress,
		"awaiting-answer": domain.AwaitingAnswer,
		"in-review":       domain.InReview,
		"done":            domain.Done,
	} {
		if string(got) != want {
			t.Errorf("got %q, want %q", got, want)
		}
	}

	want := []domain.Status{domain.Backlog, domain.Ready, domain.InProgress, domain.AwaitingAnswer, domain.InReview, domain.Done}
	if !slices.Equal(domain.Statuses, want) {
		t.Errorf("Statuses: got %v, want %v", domain.Statuses, want)
	}
	if len(domain.Statuses) != 6 {
		t.Errorf("Statuses: got %d values, want 6", len(domain.Statuses))
	}
}
