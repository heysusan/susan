package application_test

import (
	"encoding/json"
	"os"
	"testing"

	"github.com/gplanchat/susan/internal/projects/application"
	"github.com/gplanchat/susan/internal/projects/domain"
)

type columnCase struct {
	Name     string `json:"name"`
	Status   string `json:"status"`
	Progress *struct {
		Known          bool                       `json:"known"`
		Reason         string                     `json:"reason"`
		DraftingBranch bool                       `json:"draftingBranch"`
		Accepted       string                     `json:"accepted"`
		Archived       string                     `json:"archived"`
		Tasks          *struct{ Done, Total int } `json:"tasks"`
	} `json:"progress"`
	Runs    int `json:"runs"`
	LastRun struct {
		Kind   string `json:"kind"`
		Status string `json:"status"`
	} `json:"lastRun"`
	Column string `json:"column"`
}

// TestColumnOfFollowsTheSharedCases plays testdata/board-columns.json of the domain, which dashboard/src/domain/board.test.ts
// plays against columnOf: both sides place a card in the same column.
func TestColumnOfFollowsTheSharedCases(t *testing.T) {
	content, err := os.ReadFile("../domain/testdata/board-columns.json")
	if err != nil {
		t.Fatal(err)
	}
	var cases []columnCase
	if err := json.Unmarshal(content, &cases); err != nil {
		t.Fatal(err)
	}
	if len(cases) == 0 {
		t.Fatal("no case")
	}
	for _, c := range cases {
		t.Run(c.Name, func(t *testing.T) {
			var progress *application.ChangeProgress
			if p := c.Progress; p != nil {
				progress = &application.ChangeProgress{
					Known: p.Known, Reason: application.ProgressReason(p.Reason), DraftingBranch: p.DraftingBranch,
					Accepted: application.Place(p.Accepted), Archived: application.Place(p.Archived),
				}
				if p.Tasks != nil {
					progress.Tasks = &application.TaskCount{Done: p.Tasks.Done, Total: p.Tasks.Total}
				}
			}
			last := application.LastRun{Kind: application.LastRunKind(c.LastRun.Kind), Status: c.LastRun.Status}
			got := application.ColumnOf(domain.Status(c.Status), progress, c.Runs, last)
			if string(got) != c.Column {
				t.Errorf("column %s, want %s", got, c.Column)
			}
		})
	}
}
