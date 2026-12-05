package application

import (
	"context"
	"slices"
	"strings"

	"github.com/gplanchat/susan/internal/operator/domain"
)

// SetupCommitMessage is the message of the commit that prepares a repository.
const SetupCommitMessage = "chore(susan): prepare the repository for the change cycle"

// SetupFile is a file the preparation of a repository commits, with its whole content. Action is create or update; SHA is
// the blob an update replaces, so that the forge refuses the commit when the file changed since it was read.
type SetupFile struct {
	Path, Action, Reason string
	Content              []byte
	SHA                  string
}

// SetupPlan is what a repository lacks to follow the change cycle, read on its default branch.
type SetupPlan struct {
	Repository, Branch string
	Files              []SetupFile
}

// Identity is the name and the address of a person in a commit.
type Identity struct{ Name, Email string }

// RepositorySetup plans the preparation of a repository of the forge of the cluster from its default branch, and commits
// a plan in one commit whose committer is the account of the operator. A nil author makes that account the author too.
type RepositorySetup interface {
	PlanSetup(ctx context.Context, repository string) (SetupPlan, error)
	CommitSetup(ctx context.Context, plan SetupPlan, message string, author *Identity) (commit string, err error)
}

// RequestedFile is a file the caller saw in the plan it confirms.
type RequestedFile struct{ Path, Action string }

// PreparedFiles is what a preparation committed; Commit is empty when the repository lacked nothing.
type PreparedFiles struct {
	Repository, Branch, Commit string
	Files                      []SetupFile
}

// PrepareFiles plans the preparation of the repository again, from the forge, and commits it when the plan holds exactly
// the files the caller confirmed: the caller never gives a content, and a plan that changed since the caller read it is
// refused without commit. A repository that lacks nothing gives an empty result and no commit.
func (p *Preparer) PrepareFiles(ctx context.Context, name string, requested []RequestedFile, author *Identity) (PreparedFiles, error) {
	if p.Setup == nil {
		return PreparedFiles{}, &RepositorySetupDisabledError{}
	}
	repository, err := domain.ParseRepository(name)
	if err != nil {
		return PreparedFiles{}, err
	}
	if repository.External() {
		return PreparedFiles{}, &RepositoryExternalError{Repository: name}
	}
	if author != nil && !validIdentity(*author) {
		return PreparedFiles{}, &InvalidAuthorError{}
	}
	unlock := p.locks.lock("setup:" + strings.ToLower(name))
	defer unlock()
	plan, err := p.Setup.PlanSetup(ctx, repository.String())
	if err != nil {
		return PreparedFiles{}, err
	}
	out := PreparedFiles{Repository: plan.Repository, Branch: plan.Branch, Files: plan.Files}
	if len(plan.Files) == 0 {
		return out, nil
	}
	if !samePlan(plan.Files, requested) {
		return PreparedFiles{}, &PreparationOutdatedError{Repository: name}
	}
	out.Commit, err = p.Setup.CommitSetup(ctx, plan, SetupCommitMessage, author)
	if err != nil {
		return PreparedFiles{}, err
	}
	return out, nil
}

func samePlan(files []SetupFile, requested []RequestedFile) bool {
	if len(files) != len(requested) {
		return false
	}
	for _, f := range files {
		if !slices.Contains(requested, RequestedFile{Path: f.Path, Action: f.Action}) {
			return false
		}
	}
	return true
}

// validIdentity refuses what would break the header of a commit or is not an address.
func validIdentity(id Identity) bool {
	bad := func(s string) bool { return s == "" || len(s) > 255 || strings.ContainsAny(s, "\r\n<>\x00") }
	return !bad(id.Name) && !bad(id.Email) && strings.Contains(id.Email, "@")
}

// RepositorySetupDisabledError means the operator cannot prepare repositories: it has no admin token of the forge, or does
// not know the current runner image of the cluster.
type RepositorySetupDisabledError struct{}

func (*RepositorySetupDisabledError) Error() string {
	return "The preparation of repositories is off on this operator."
}

// PreparationOutdatedError means the files the caller confirmed are not those the repository lacks now: it changed since
// the caller read it. Nothing is committed.
type PreparationOutdatedError struct {
	Repository string
	Err        error
}

func (*PreparationOutdatedError) Error() string {
	return "The repository changed since its preparation was read."
}
func (e *PreparationOutdatedError) Unwrap() error { return e.Err }

// InvalidAuthorError means the author of a preparation has no valid name or address. Nothing is committed.
type InvalidAuthorError struct{}

func (*InvalidAuthorError) Error() string {
	return "The author of the commit needs a name and an e-mail address."
}

// DefaultBranchProtectedError means the forge refused the commit on the default branch (403): a protection of the branch
// keeps the account of the operator from pushing there. Nothing is committed.
type DefaultBranchProtectedError struct {
	Repository, Branch string
	Err                error
}

func (*DefaultBranchProtectedError) Error() string {
	return "The forge refused the commit on the default branch of the repository."
}
func (e *DefaultBranchProtectedError) Unwrap() error { return e.Err }
