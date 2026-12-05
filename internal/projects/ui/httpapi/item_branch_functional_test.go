package httpapi_test

import (
	"reflect"
	"testing"

	"github.com/gplanchat/susan/internal/projects/application"
	"github.com/gplanchat/susan/internal/projects/domain"
)

// branches gives every item the same build branch, or none when found is false.
type branches struct {
	branch application.BuildBranch
	found  bool
}

func (b branches) BuildBranch(*domain.Item) (application.BuildBranch, bool) { return b.branch, b.found }

func TestItemBuildBranchInReads(t *testing.T) {
	t.Run("an item whose build branch is on the forge returns it with its open pull request", func(t *testing.T) {
		r := newRig(t)
		r.svc.Branches = branches{application.BuildBranch{Name: "test/smoke", DefaultBranch: "main", Ahead: 2, PullRequest: 12}, true}
		id := createItem(t, r, "susan")

		want := map[string]any{"name": "test/smoke", "defaultBranch": "main", "ahead": float64(2), "pullRequest": float64(12)}
		for read, item := range reads(t, r, id) {
			if got := item["buildBranch"]; !reflect.DeepEqual(got, want) {
				t.Errorf("%s returns the build branch %v, want %v", read, got, want)
			}
		}
	})

	t.Run("without an open pull request, pullRequest is null; without a branch, the key is absent", func(t *testing.T) {
		r := newRig(t)
		r.svc.Branches = branches{application.BuildBranch{Name: "test/smoke", DefaultBranch: "main", Ahead: 1}, true}
		id := createItem(t, r, "susan")
		for read, item := range reads(t, r, id) {
			if b, _ := item["buildBranch"].(map[string]any); b == nil || b["pullRequest"] != nil {
				t.Errorf("%s returns the build branch %v, want pullRequest null", read, item["buildBranch"])
			}
		}

		r.svc.Branches = branches{}
		for read, item := range reads(t, r, id) {
			if b, ok := item["buildBranch"]; ok {
				t.Errorf("%s returns a buildBranch key %v for an item without build branch", read, b)
			}
		}
	})
}
