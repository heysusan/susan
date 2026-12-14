package wiring_test

import (
	"context"
	"testing"

	projapp "github.com/gplanchat/susan/internal/projects/application"

	"github.com/gplanchat/susan/cmd/nexus-dashboard/wiring"
)

var _ projapp.BranchHeadReader = wiring.BranchHeads{}

func TestBranchHeads(t *testing.T) {
	heads := wiring.BranchHeads{
		Files:     &fakeFiles{head: map[string]string{"gplanchat/park@change/export-csv": "c0ffee1"}},
		Directory: directory{"park": "gplanchat/park"},
	}
	cases := []struct {
		name, project, branch string
		sha                   string
		found                 bool
	}{
		{"a listed project gives the head of the forge", "park", "change/export-csv", "c0ffee1", true},
		{"an unlisted project gives no head", "ghost", "change/export-csv", "", false},
		{"a missing branch gives no head", "park", "change/unknown", "", false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			sha, found, err := heads.Head(context.Background(), c.project, c.branch)
			if err != nil {
				t.Fatalf("Head: %v", err)
			}
			if sha != c.sha || found != c.found {
				t.Fatalf("Head(%q, %q) = (%q, %v), want (%q, %v)", c.project, c.branch, sha, found, c.sha, c.found)
			}
		})
	}
}
