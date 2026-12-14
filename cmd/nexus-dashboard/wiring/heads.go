package wiring

import "context"

// BranchHeads reads the head commit of a branch of a project on the forge, through the repository that Directory gives.
// A project the directory does not list has no head: found is false.
type BranchHeads struct {
	Files     FileSource
	Directory interface {
		Repository(project string) (string, bool)
	}
}

// Head gives the head commit of branch in the repository of project.
func (h BranchHeads) Head(ctx context.Context, project, branch string) (sha string, found bool, err error) {
	repository, ok := h.Directory.Repository(project)
	if !ok || repository == "" {
		return "", false, nil
	}
	return h.Files.Commit(ctx, repository, branch)
}
