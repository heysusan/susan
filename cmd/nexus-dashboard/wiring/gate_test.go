package wiring_test

import (
	"context"
	"errors"
	"slices"
	"testing"

	projapp "github.com/gplanchat/susan/internal/projects/application"
	"github.com/gplanchat/susan/internal/projects/infrastructure/forgejo"

	"github.com/gplanchat/susan/cmd/nexus-dashboard/wiring"
)

var _ wiring.GateFiles = (*forgejo.Forge)(nil)

// gateForge is a forge in memory for the gate: heads of branches, default branches, files at a commit and the paths
// that a head changed since its merge base.
type gateForge struct {
	defaults map[string]string            // repository -> default branch
	head     map[string]string            // "repository@branch" -> commit
	files    map[string]map[string]string // commit -> path -> content
	changed  map[string][]string          // head commit -> changed paths
	err      error                        // returned by every call when set
}

func (f *gateForge) File(_ context.Context, _, ref, path string) ([]byte, bool, error) {
	if f.err != nil {
		return nil, false, f.err
	}
	content, ok := f.files[ref][path]
	return []byte(content), ok, nil
}

func (f *gateForge) Commit(_ context.Context, repository, branch string) (string, bool, error) {
	if f.err != nil {
		return "", false, f.err
	}
	sha, ok := f.head[repository+"@"+branch]
	return sha, ok, nil
}

func (f *gateForge) DefaultBranch(_ context.Context, repository string) (string, bool, error) {
	if f.err != nil {
		return "", false, f.err
	}
	branch, ok := f.defaults[repository]
	return branch, ok, nil
}

func (f *gateForge) MergeBase(_ context.Context, _, _, _ string) (string, error) {
	return "base", f.err
}

func (f *gateForge) ChangedPaths(_ context.Context, _, _, to string) ([]string, error) {
	if f.err != nil {
		return nil, f.err
	}
	return f.changed[to], nil
}

func newGateForge() *gateForge {
	return &gateForge{
		defaults: map[string]string{"gplanchat/park": "main"},
		head: map[string]string{
			"gplanchat/park@main":              "m41n",
			"gplanchat/park@change/export-csv": "c0ffee1",
		},
		files: map[string]map[string]string{
			"m41n": {".awf/languages.yaml": "go: new\n"},
			"c0ffee1": {
				".awf/workflows/x.yaml": "name: x\n",
				".awf/briefs/b.md":      "# Brief\n",
				".awf/languages.yaml":   "go: new\n",
			},
		},
		changed: map[string][]string{
			"c0ffee1": {".awf/workflows/x.yaml", ".awf/briefs/b.md", ".awf/languages.yaml", "README.md"},
		},
	}
}

func gateReader(f *gateForge) wiring.GateReader {
	return wiring.GateReader{Files: f, Directory: directory{"park": "gplanchat/park"}}
}

func TestGateReaderTooling(t *testing.T) {
	t.Run("a tooling path the branch added is listed, a brief and a path equal to main are not", func(t *testing.T) {
		paths, err := gateReader(newGateForge()).Tooling(context.Background(), "park", "c0ffee1", "m41n")
		if err != nil {
			t.Fatalf("Tooling: %v", err)
		}
		if !slices.Equal(paths, []string{".awf/workflows/x.yaml"}) {
			t.Fatalf("Tooling = %q, want [.awf/workflows/x.yaml]", paths)
		}
	})
	t.Run("a forge failure gives ForgeUnavailableError", func(t *testing.T) {
		f := newGateForge()
		f.err = errors.New("connection refused")
		_, err := gateReader(f).Tooling(context.Background(), "park", "c0ffee1", "m41n")
		var unavailable *projapp.ForgeUnavailableError
		if !errors.As(err, &unavailable) || !errors.Is(err, f.err) {
			t.Fatalf("Tooling error = %v, want ForgeUnavailableError wrapping the forge error", err)
		}
	})
}

func TestGateReaderDefaultHead(t *testing.T) {
	t.Run("the default branch and its head", func(t *testing.T) {
		branch, sha, err := gateReader(newGateForge()).DefaultHead(context.Background(), "park")
		if err != nil {
			t.Fatalf("DefaultHead: %v", err)
		}
		if branch != "main" || sha != "m41n" {
			t.Fatalf("DefaultHead = (%q, %q), want (main, m41n)", branch, sha)
		}
	})
	t.Run("a repository with no default branch gives DefaultBranchMissingError", func(t *testing.T) {
		f := newGateForge()
		f.defaults = map[string]string{}
		_, _, err := gateReader(f).DefaultHead(context.Background(), "park")
		var missing *projapp.DefaultBranchMissingError
		if !errors.As(err, &missing) || missing.Repository != "gplanchat/park" {
			t.Fatalf("DefaultHead error = %v, want DefaultBranchMissingError for gplanchat/park", err)
		}
	})
}

func TestGateReaderHead(t *testing.T) {
	cases := []struct {
		name, branch, sha string
		found             bool
	}{
		{"the head of change/export-csv", "change/export-csv", "c0ffee1", true},
		{"a branch not found gives found false", "change/unknown", "", false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			sha, found, err := gateReader(newGateForge()).Head(context.Background(), "park", c.branch)
			if err != nil {
				t.Fatalf("Head: %v", err)
			}
			if sha != c.sha || found != c.found {
				t.Fatalf("Head(%q) = (%q, %v), want (%q, %v)", c.branch, sha, found, c.sha, c.found)
			}
		})
	}
}
