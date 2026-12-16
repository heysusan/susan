package domain

import (
	"slices"
	"strings"
)

// IsToolingPath tells whether path, relative to the repository root, is a tooling path of the factory: under `.awf/`,
// except `.awf/briefs/` and `.awf/status/` (design D3).
func IsToolingPath(path string) bool {
	return strings.HasPrefix(path, ".awf/") &&
		!strings.HasPrefix(path, ".awf/briefs/") &&
		!strings.HasPrefix(path, ".awf/status/")
}

// ToolingPaths returns the tooling paths of changed, without duplicates, sorted.
func ToolingPaths(changed []string) []string {
	var paths []string
	for _, path := range changed {
		if IsToolingPath(path) {
			paths = append(paths, path)
		}
	}
	slices.Sort(paths)
	return slices.Compact(paths)
}
