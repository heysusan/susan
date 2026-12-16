package domain_test

import (
	"slices"
	"testing"

	"github.com/gplanchat/susan/internal/projects/domain"
)

// Spec branch-merge, requirement "No verification of a branch that changes its tooling paths": a tooling path is a
// path under `.awf/` of the repository root, except `.awf/briefs/` and `.awf/status/` (design D3).
func TestToolingPaths(t *testing.T) {
	cases := []struct {
		name    string
		changed []string
		want    []string
	}{
		{"a workflow added by the branch is a tooling path", []string{".awf/workflows/x.yaml"}, []string{".awf/workflows/x.yaml"}},
		{"a file at the root of .awf is a tooling path", []string{".awf/factory.json"}, []string{".awf/factory.json"}},
		{"a script under .awf is a tooling path", []string{".awf/scripts/a.sh"}, []string{".awf/scripts/a.sh"}},
		{"a brief under .awf/briefs is not a tooling path", []string{".awf/briefs/b.md"}, nil},
		{"a record under .awf/status is not a tooling path", []string{".awf/status/egm/review.md"}, nil},
		{"a file under .claude is not a tooling path", []string{".claude/settings.json"}, nil},
		{"a folder whose name starts with .awf is not a tooling path", []string{".awfx/y"}, nil},
		{"an .awf folder below the root is not a tooling path", []string{"susan/.awf/z"}, nil},
		{"a path given twice is kept once", []string{".awf/workflows/x.yaml", ".awf/workflows/x.yaml"}, []string{".awf/workflows/x.yaml"}},
		{
			"only the tooling paths of a mixed list are kept, sorted",
			[]string{"docs/merge-change.yaml", ".awf/workflows/merge-change.yaml", ".awf/briefs/b.md", ".awf/factory.json"},
			[]string{".awf/factory.json", ".awf/workflows/merge-change.yaml"},
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := domain.ToolingPaths(c.changed)
			if len(got) == 0 && len(c.want) == 0 {
				return
			}
			if !slices.Equal(got, c.want) {
				t.Errorf("ToolingPaths(%q) = %q, want %q", c.changed, got, c.want)
			}
		})
	}
}

func TestIsToolingPath(t *testing.T) {
	cases := map[string]bool{
		".awf/workflows/x.yaml":     true,
		".awf/factory.json":         true,
		".awf/scripts/a.sh":         true,
		".awf/briefs/b.md":          false,
		".awf/status/egm/review.md": false,
		".claude/settings.json":     false,
		".awfx/y":                   false,
		"susan/.awf/z":              false,
	}
	for path, want := range cases {
		t.Run(path, func(t *testing.T) {
			if got := domain.IsToolingPath(path); got != want {
				t.Errorf("IsToolingPath(%q) = %v, want %v", path, got, want)
			}
		})
	}
}
