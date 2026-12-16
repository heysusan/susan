package forgejo

import (
	"context"
	"slices"
)

// ChangedPaths lists the paths that the commits of repository between from and to change
// (GET /repos/{owner}/{repo}/compare/{from}...{to}). A renamed file gives its new and its former name.
//
// Forgejo 17.0.1 lists a rename as its new name "added" and its former name "removed", lists a path changed in two
// commits twice, and ignores "page" and "limit": one call reads every file, and each path is kept once.
func (f *Forge) ChangedPaths(ctx context.Context, repository, from, to string) ([]string, error) {
	var compare struct {
		Files []struct {
			Filename string `json:"filename"`
		} `json:"files"`
	}
	if err := f.get(ctx, "/repos/"+repository+"/compare/"+escapePath(from)+"..."+escapePath(to), nil, &compare); err != nil {
		return nil, err
	}
	paths := []string{}
	for _, file := range compare.Files {
		if !slices.Contains(paths, file.Filename) {
			paths = append(paths, file.Filename)
		}
	}
	return paths, nil
}
