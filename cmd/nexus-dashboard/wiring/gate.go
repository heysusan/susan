package wiring

import (
	"bytes"
	"context"

	projapp "github.com/gplanchat/susan/internal/projects/application"
	projdomain "github.com/gplanchat/susan/internal/projects/domain"
)

// GateFiles is what the gate reads from the forge: files and heads of branches, the default branch of a repository,
// and the paths changed between two commits. *forgejo.Forge satisfies it.
type GateFiles interface {
	File(ctx context.Context, repository, ref, path string) (content []byte, found bool, err error)
	Commit(ctx context.Context, repository, branch string) (sha string, found bool, err error)
	DefaultBranch(ctx context.Context, repository string) (branch string, found bool, err error)
	ChangedPaths(ctx context.Context, repository, from, to string) ([]string, error)
}

// GateReader reads, for the gate of a project, the heads of its branches and the tooling paths a branch changed.
type GateReader struct {
	Files     GateFiles
	Directory interface {
		Repository(project string) (string, bool)
	}
}

// DefaultHead gives the default branch of the repository of project and its head.
func (g GateReader) DefaultHead(ctx context.Context, project string) (branch, sha string, err error) {
	repository, _ := g.Directory.Repository(project)
	branch, found, err := g.Files.DefaultBranch(ctx, repository)
	if err != nil {
		return "", "", &projapp.ForgeUnavailableError{Err: err}
	}
	if found {
		sha, found, err = g.Files.Commit(ctx, repository, branch)
		if err != nil {
			return "", "", &projapp.ForgeUnavailableError{Err: err}
		}
	}
	if !found {
		return "", "", &projapp.DefaultBranchMissingError{Repository: repository}
	}
	return branch, sha, nil
}

// Head gives the head of branch in the repository of project.
func (g GateReader) Head(ctx context.Context, project, branch string) (sha string, found bool, err error) {
	repository, _ := g.Directory.Repository(project)
	sha, found, err = g.Files.Commit(ctx, repository, branch)
	if err != nil {
		return "", false, &projapp.ForgeUnavailableError{Err: err}
	}
	return sha, found, nil
}

// Tooling lists the tooling paths that head changed and whose content differs from the one at main.
// The compare route of the forge lists the changes since the merge base of main and head (task 1.1), so no merge
// base is read here.
func (g GateReader) Tooling(ctx context.Context, project, head, main string) ([]string, error) {
	repository, _ := g.Directory.Repository(project)
	changed, err := g.Files.ChangedPaths(ctx, repository, main, head)
	if err != nil {
		return nil, &projapp.ForgeUnavailableError{Err: err}
	}
	paths := []string{}
	for _, path := range projdomain.ToolingPaths(changed) {
		atHead, inHead, err := g.Files.File(ctx, repository, head, path)
		if err != nil {
			return nil, &projapp.ForgeUnavailableError{Err: err}
		}
		atMain, inMain, err := g.Files.File(ctx, repository, main, path)
		if err != nil {
			return nil, &projapp.ForgeUnavailableError{Err: err}
		}
		if inHead != inMain || !bytes.Equal(atHead, atMain) {
			paths = append(paths, path)
		}
	}
	return paths, nil
}
