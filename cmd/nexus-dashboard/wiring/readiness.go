package wiring

import (
	"context"

	projapp "github.com/gplanchat/susan/internal/projects/application"
	"github.com/gplanchat/susan/internal/repoprep"
)

// ReadinessFiles is what the readiness of a repository reads of the forge, with the read-only token of the dashboard.
type ReadinessFiles interface {
	DefaultBranch(ctx context.Context, repository string) (branch string, found bool, err error)
	Commit(ctx context.Context, repository, branch string) (sha string, found bool, err error)
	File(ctx context.Context, repository, ref, path string) (content []byte, found bool, err error)
	Entries(ctx context.Context, repository, ref, dir string) (names []string, found bool, err error)
}

// PreparationFile is a file of the readiness that a person confirmed, without its content.
type PreparationFile struct{ Path, Action string }

// Author is the person who confirms a preparation, as the sign-in of the dashboard names them.
type Author struct{ Name, Email string }

// PreparationResult is what the operator committed; Commit is empty when the repository lacked nothing.
type PreparationResult struct {
	Branch, Commit string
	Files          []PreparationFile
}

// RepositoryFilesPreparer asks the operator, which holds a token of the forge that writes, to commit the preparation of a
// repository. Its errors are refusals for the person.
type RepositoryFilesPreparer interface {
	PrepareRepositoryFiles(ctx context.Context, repository string, files []PreparationFile, author *Author) (PreparationResult, error)
}

// Readiness is what a repository lacks to follow the change cycle, read at the head of its default branch.
type Readiness struct {
	Repository, Branch string
	Result             repoprep.Result
}

// RepositoryReadiness reads the readiness of a repository of the forge, and has the operator commit its preparation. Image
// is the current runner-flow image of the cluster; empty: no readiness.
type RepositoryReadiness struct {
	Files    ReadinessFiles
	Operator RepositoryFilesPreparer
	Image    string
}

// Readiness plans, with the rules the operator applies before it commits, what the repository "owner/name" lacks on its
// default branch. Every file is read at one commit.
func (r RepositoryReadiness) Readiness(ctx context.Context, repository string) (Readiness, error) {
	if r.Image == "" || r.Files == nil {
		return Readiness{}, &ReadinessUnavailableError{}
	}
	branch, found, err := r.Files.DefaultBranch(ctx, repository)
	if err != nil {
		return Readiness{}, forgeFailure(repository, err)
	}
	if !found {
		return Readiness{}, &RepositoryUnreadableError{Repository: repository}
	}
	sha, found, err := r.Files.Commit(ctx, repository, branch)
	if err != nil {
		return Readiness{}, forgeFailure(repository, err)
	}
	if !found {
		return Readiness{}, &RepositoryUnreadableError{Repository: repository, Branch: branch}
	}
	result, err := repoprep.Plan(commitSource{ctx: ctx, files: r.Files, repository: repository, ref: sha}, r.Image)
	if err != nil {
		return Readiness{}, forgeFailure(repository, err)
	}
	return Readiness{Repository: repository, Branch: branch, Result: result}, nil
}

// Prepare has the operator commit the files the person confirmed; the operator plans them again and refuses a list that is
// no longer the plan.
func (r RepositoryReadiness) Prepare(ctx context.Context, repository string, files []PreparationFile, author *Author) (PreparationResult, error) {
	if r.Operator == nil {
		return PreparationResult{}, &ReadinessUnavailableError{}
	}
	return r.Operator.PrepareRepositoryFiles(ctx, repository, files, author)
}

type commitSource struct {
	ctx             context.Context
	files           ReadinessFiles
	repository, ref string
}

func (s commitSource) File(path string) ([]byte, bool, error) {
	return s.files.File(s.ctx, s.repository, s.ref, path)
}

func (s commitSource) Dir(path string) (bool, error) {
	names, found, err := s.files.Entries(s.ctx, s.repository, s.ref, path)
	return found && len(names) > 0, err
}

var (
	_ projapp.OperatorRefusal = (*ReadinessUnavailableError)(nil)
	_ projapp.OperatorRefusal = (*PreparationUnansweredError)(nil)
	_ projapp.OperatorRefusal = (*PreparationOutdatedError)(nil)
)

// ReadinessUnavailableError means the dashboard does not know the current runner image of the cluster
// (NEXUS_DASHBOARD_RUNNER_IMAGE), or has no forge or operator to read and prepare repositories.
type ReadinessUnavailableError struct{}

func (*ReadinessUnavailableError) Error() string {
	return "The dashboard cannot read the readiness of repositories: no runner image, forge or operator."
}

func (*ReadinessUnavailableError) Refusal() (code, title, hint string) {
	return "readiness_unavailable",
		"Le tableau de bord ne peut pas vérifier la préparation des dépôts",
		"Il ne connaît pas l'image courante des runs (NEXUS_DASHBOARD_RUNNER_IMAGE, posée par le chart) ou n'a pas de forge. Mettez à jour la release du chart, puis rechargez la page."
}

// PreparationUnansweredError means the operator did not answer the preparation of a repository; the cause says how.
type PreparationUnansweredError struct {
	Repository string
	Err        error
}

func (*PreparationUnansweredError) Error() string {
	return "The operator did not answer the preparation of the repository."
}
func (e *PreparationUnansweredError) Unwrap() error { return e.Err }

func (e *PreparationUnansweredError) Refusal() (code, title, hint string) {
	return "preparation_unanswered",
		"L'opérateur n'a pas répondu à la préparation du dépôt « " + e.Repository + " »",
		"Le commit a pu se faire ou non : relisez la préparation du dépôt avant de relancer. Si l'opérateur ne répond toujours pas, vérifiez qu'il tourne."
}

// PreparationOutdatedError means the operator found other files to commit than those the person confirmed: the repository
// changed since the readiness was read. Nothing was committed.
type PreparationOutdatedError struct {
	Repository string
	Err        error
}

func (*PreparationOutdatedError) Error() string {
	return "The repository changed since its readiness was read."
}
func (e *PreparationOutdatedError) Unwrap() error { return e.Err }

func (e *PreparationOutdatedError) Refusal() (code, title, hint string) {
	return "preparation_outdated",
		"Le dépôt « " + e.Repository + " » a changé depuis la lecture de sa préparation",
		"Rien n'a été committé. Relisez la préparation, vérifiez la nouvelle liste de fichiers, puis committez-la."
}
