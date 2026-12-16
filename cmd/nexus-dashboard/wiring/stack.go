package wiring

import (
	"context"
	"errors"
	"log/slog"
	"net/http"

	"github.com/gplanchat/susan/internal/factoryruntime"
	projapp "github.com/gplanchat/susan/internal/projects/application"
	projects "github.com/gplanchat/susan/internal/projects/domain"
	"github.com/gplanchat/susan/internal/projects/infrastructure/forgejo"
)

// Stack is the services a run needs next to its agent, as the operator takes them in a request: the Compose files of the project,
// read from its repository, and the commit the run clones.
type Stack struct {
	Compose    []string
	Files      map[string]string
	Profiles   []string
	AllowRoot  []string
	Repository StackRepository
	Image      string // runtime.image: the image of the agent, derived from nexus-runner; empty: the base image
}

// StackRepository is the clone of the project the run works in.
type StackRepository struct{ URL, Ref string }

// StackSource says which stack a project's run gets. It returns nil when the project has no repository on the forge of the
// cluster; a project with such a repository either gets its stack or an error that says why the run cannot clone it.
type StackSource interface {
	Stack(ctx context.Context, project string) (*Stack, error)
	// StackAt reads the stack of project at the commit ref.
	StackAt(ctx context.Context, project, ref string) (*Stack, error)
}

// FileSource is what the stack reader needs of the forge: the head of a branch and the files of a commit.
type FileSource interface {
	Commit(ctx context.Context, repository, branch string) (sha string, found bool, err error)
	File(ctx context.Context, repository, ref, path string) (content []byte, found bool, err error)
	CloneURL(repository string) string
}

// StackReader reads the `runtime` section of .awf/factory.json at the head of Branch and the files it lists, so that the run clones
// the commit whose files were read. The repository of a project is the one Directory gives; a project unlisted, without
// repository or on an external forge has no stack. A project whose repository is on the forge of the cluster never gets a
// run without its clone: a repository the forge does not show, or a factory without runtime section, is an error.
type StackReader struct {
	Files     FileSource
	Directory interface {
		Repository(project string) (string, bool)
		Loaded() bool // false until the list of the projects is read: no project can be told to have no repository
	}
	Log    *slog.Logger // nil: no warning for a repository on an external forge
	Branch string       // "main" when empty
}

var _ StackSource = StackReader{}

func (r StackReader) Stack(ctx context.Context, project string) (*Stack, error) {
	return r.stack(ctx, project, "")
}

// StackAt reads the runtime section and its files at the commit ref, with no read of a branch head; the run clones ref.
func (r StackReader) StackAt(ctx context.Context, project, ref string) (*Stack, error) {
	return r.stack(ctx, project, ref)
}

// stack reads the stack of project at sha, at the head of Branch when sha is empty.
func (r StackReader) stack(ctx context.Context, project, sha string) (*Stack, error) {
	if !r.Directory.Loaded() {
		return nil, &ProjectDirectoryNotLoadedError{Project: project}
	}
	repository, ok := r.Directory.Repository(project)
	if !ok || repository == "" {
		return nil, nil
	}
	if projects.IsExternalRepository(repository) {
		if r.Log != nil {
			r.Log.WarnContext(ctx, "the repository of the project is on an external forge: the run starts without stack and without clone",
				"project", project, "repository", repository)
		}
		return nil, nil
	}
	if sha == "" {
		branch := r.Branch
		if branch == "" {
			branch = "main"
		}
		head, found, err := r.Files.Commit(ctx, repository, branch)
		if err != nil {
			return nil, forgeFailure(repository, err)
		}
		if !found {
			// The forge answers 404 for a branch that does not exist, and for a repository the token cannot see.
			return nil, &RepositoryUnreadableError{Repository: repository, Branch: branch}
		}
		sha = head
	}
	raw, found, err := r.Files.File(ctx, repository, sha, ".awf/factory.json")
	if err != nil {
		return nil, forgeFailure(repository, err)
	}
	if !found {
		return nil, &FactoryRuntimeMissingError{Repository: repository, Problem: NoFactoryFile}
	}
	section, err := factoryruntime.Read(raw, func(name string) ([]byte, bool, error) {
		return r.Files.File(ctx, repository, sha, name)
	})
	var problem *factoryruntime.Error
	if errors.As(err, &problem) {
		switch problem.Problem {
		case factoryruntime.NoRuntime:
			return nil, &FactoryRuntimeMissingError{Repository: repository, Problem: NoRuntimeSection, Err: problem}
		case factoryruntime.ImageWithoutFiles:
			return nil, &ImageWithoutStackError{Repository: repository, Err: problem}
		case factoryruntime.MissingFile:
			return nil, &MissingStackFileError{Repository: repository, File: problem.File, Err: problem}
		default:
			return nil, &InvalidRuntimeError{Repository: repository, Err: problem}
		}
	}
	if err != nil {
		return nil, forgeFailure(repository, err)
	}
	if len(section.Compose) == 0 {
		// The operator clones a repository only with a Compose stack: a run without one would start without its clone.
		return nil, &FactoryRuntimeMissingError{Repository: repository, Problem: NoComposeFiles}
	}
	return &Stack{
		Compose: section.Compose, Files: section.Files, Profiles: section.Profiles, AllowRoot: section.AllowRoot,
		Repository: StackRepository{URL: r.Files.CloneURL(repository), Ref: sha}, Image: section.Image,
	}, nil
}

// forgeFailure converts a failed read of the forge: a file larger than the adapter reads, a 401 or 403 that denies the account
// of the dashboard, anything else a forge that did not answer.
func forgeFailure(repository string, err error) error {
	var large *forgejo.FileTooLargeError
	if errors.As(err, &large) {
		return &StackFileTooLargeError{Repository: repository, File: large.Path, Err: err}
	}
	var status *forgejo.StatusError
	if errors.As(err, &status) && (status.Status == http.StatusUnauthorized || status.Status == http.StatusForbidden) {
		return &ForgeAccessDeniedError{Repository: repository, Status: status.Status, Err: err}
	}
	return &ForgeUnreachableError{Repository: repository, Err: err}
}

// The errors of the stack are refusals for the person who starts the run: the board shows their title and hint.
var (
	_ projapp.OperatorRefusal = (*ProjectDirectoryNotLoadedError)(nil)
	_ projapp.OperatorRefusal = (*RepositoryUnreadableError)(nil)
	_ projapp.OperatorRefusal = (*StackFileTooLargeError)(nil)
	_ projapp.OperatorRefusal = (*ForgeAccessDeniedError)(nil)
	_ projapp.OperatorRefusal = (*ForgeUnreachableError)(nil)
	_ projapp.OperatorRefusal = (*FactoryRuntimeMissingError)(nil)
	_ projapp.OperatorRefusal = (*ImageWithoutStackError)(nil)
	_ projapp.OperatorRefusal = (*InvalidRuntimeError)(nil)
	_ projapp.OperatorRefusal = (*MissingStackFileError)(nil)
)

// ProjectDirectoryNotLoadedError means the dashboard has not read the list of the projects from the operator yet, as right
// after a restart: it cannot know the repository of the project, so the run would start without its clone.
type ProjectDirectoryNotLoadedError struct {
	Project string
}

func (*ProjectDirectoryNotLoadedError) Error() string {
	return "The directory of the projects has not been read from the operator yet."
}

func (*ProjectDirectoryNotLoadedError) Refusal() (code, title, hint string) {
	return "project_directory_not_loaded",
		"Le tableau de bord n'a pas encore lu la liste des projets",
		"Il vient de démarrer et ne connaît pas encore le dépôt du projet, que le run doit cloner. Aucun run n'a été lancé. Relancez l'action dans quelques secondes ; si le message revient, vérifiez que l'opérateur répond."
}

// RepositoryUnreadableError means the forge answered 404 for the branch of the stack, or for the repository itself when Branch
// is empty: the branch does not exist, or the account
// of the dashboard (FORGEJO_TOKEN) cannot read the repository, which the forge does not tell apart.
type RepositoryUnreadableError struct {
	Repository, Branch string
}

func (*RepositoryUnreadableError) Error() string {
	return "The repository of the project or its branch cannot be read on the forge."
}

func (e *RepositoryUnreadableError) Refusal() (code, title, hint string) {
	if e.Branch == "" {
		return "repository_unreadable",
			"Le tableau de bord ne peut pas lire le dépôt « " + e.Repository + " »",
			"Soit ce dépôt n'existe pas sur la forge du cluster, soit le compte de forge du tableau de bord n'y a pas accès. Vérifiez son nom, ou donnez à ce compte l'accès en lecture au dépôt sur Forgejo, puis rechargez la page."
	}
	return "repository_unreadable",
		"Le tableau de bord ne peut pas lire la branche « " + e.Branch + " » du dépôt « " + e.Repository + " »",
		"Soit le compte de forge du tableau de bord n'a pas accès à ce dépôt, soit la branche n'existe pas. Donnez à ce compte l'accès en lecture au dépôt sur Forgejo, ou créez la branche, puis relancez l'action."
}

// StackFileTooLargeError means a file of the stack, or .awf/factory.json, is larger than the dashboard reads (1 MiB).
type StackFileTooLargeError struct {
	Repository, File string
	Err              error
}

func (*StackFileTooLargeError) Error() string {
	return "A file of the stack of the project is too large to be read."
}
func (e *StackFileTooLargeError) Unwrap() error { return e.Err }

func (e *StackFileTooLargeError) Refusal() (code, title, hint string) {
	return "factory_runtime_file_too_large",
		"Le fichier « " + e.File + " » du dépôt « " + e.Repository + " » est trop gros pour être lu",
		"Le tableau de bord lit au plus 1 Mio par fichier de configuration. Réduisez ce fichier, ou retirez-le de la section « runtime » de .awf/factory.json, puis relancez l'action."
}

// ForgeAccessDeniedError means the forge answered 401 or 403 to the account of the dashboard; Status is that answer.
type ForgeAccessDeniedError struct {
	Repository string
	Status     int
	Err        error
}

func (*ForgeAccessDeniedError) Error() string {
	return "The forge denied the account of the dashboard the repository of the project."
}
func (e *ForgeAccessDeniedError) Unwrap() error { return e.Err }

func (e *ForgeAccessDeniedError) Refusal() (code, title, hint string) {
	return "forge_access_denied",
		"Le compte de forge du tableau de bord n'a pas accès au dépôt « " + e.Repository + " »",
		"Le jeton de forge du tableau de bord (FORGEJO_TOKEN) est absent, expiré ou sans droit sur ce dépôt. Renouvelez le jeton ou donnez à son compte l'accès en lecture au dépôt sur Forgejo, puis relancez l'action."
}

// ForgeUnreachableError means the forge did not answer the reads of the stack; the cause says how.
type ForgeUnreachableError struct {
	Repository string
	Err        error
}

func (*ForgeUnreachableError) Error() string {
	return "The forge did not answer the read of the stack of the project."
}
func (e *ForgeUnreachableError) Unwrap() error { return e.Err }

func (e *ForgeUnreachableError) Refusal() (code, title, hint string) {
	return "forge_unreachable",
		"La forge n'a pas répondu à la lecture du dépôt « " + e.Repository + " »",
		"Aucun run n'a été lancé. Vérifiez que Forgejo répond, puis relancez l'action dans un moment."
}

// FactoryProblem names what .awf/factory.json lacks for the run to get its clone.
type FactoryProblem string

const (
	NoFactoryFile    FactoryProblem = "no-factory-file"    // the repository has no .awf/factory.json
	NoRuntimeSection FactoryProblem = "no-runtime-section" // the file has no runtime section
	NoComposeFiles   FactoryProblem = "no-compose-files"   // runtime.files is empty
)

// FactoryRuntimeMissingError means the repository declares no Compose stack. The operator clones the repository of a run only
// with its stack, so the run would start without its clone.
type FactoryRuntimeMissingError struct {
	Repository string
	Problem    FactoryProblem
	Err        error
}

func (*FactoryRuntimeMissingError) Error() string {
	return "The repository of the project declares no runtime stack in .awf/factory.json."
}
func (e *FactoryRuntimeMissingError) Unwrap() error { return e.Err }

func (e *FactoryRuntimeMissingError) Refusal() (code, title, hint string) {
	switch e.Problem {
	case NoFactoryFile:
		title = "Le dépôt « " + e.Repository + " » n'a pas de fichier .awf/factory.json"
	case NoRuntimeSection:
		title = "Le fichier .awf/factory.json du dépôt « " + e.Repository + " » n'a pas de section « runtime »"
	default:
		title = "La section « runtime » du fichier .awf/factory.json du dépôt « " + e.Repository + " » ne liste aucun fichier Compose"
	}
	return "factory_runtime_missing", title,
		"Le run a besoin de cette section pour cloner le dépôt. Ajoutez à .awf/factory.json une section « runtime » dont « files » liste au moins un fichier Compose, poussez-la sur la branche principale, puis relancez l'action."
}

// ImageWithoutStackError means the runtime section names an image but no Compose file: the operator takes the image of the
// agent with the stack only, so the run would start on the base image without a word.
type ImageWithoutStackError struct {
	Repository string
	Err        error
}

func (*ImageWithoutStackError) Error() string {
	return "The runtime section of .awf/factory.json names an image without Compose files."
}
func (e *ImageWithoutStackError) Unwrap() error { return e.Err }

func (e *ImageWithoutStackError) Refusal() (code, title, hint string) {
	return "factory_runtime_image_without_files",
		"La section « runtime » du dépôt « " + e.Repository + " » nomme une image sans fichier Compose",
		"L'image de l'agent ne s'emploie qu'avec une stack. Listez au moins un fichier Compose dans « runtime.files » de .awf/factory.json, puis relancez l'action."
}

// InvalidRuntimeError means .awf/factory.json is not valid JSON; the cause says where.
type InvalidRuntimeError struct {
	Repository string
	Err        error
}

func (*InvalidRuntimeError) Error() string {
	return "The runtime section of .awf/factory.json cannot be read."
}
func (e *InvalidRuntimeError) Unwrap() error { return e.Err }

func (e *InvalidRuntimeError) Refusal() (code, title, hint string) {
	return "factory_runtime_invalid",
		"Le fichier .awf/factory.json du dépôt « " + e.Repository + " » n'est pas un JSON valable",
		"Corrigez la syntaxe du fichier, par exemple avec jq . .awf/factory.json, poussez-le, puis relancez l'action."
}

// MissingStackFileError means a file the runtime section lists is not in the repository at the commit of the run.
type MissingStackFileError struct {
	Repository, File string
	Err              error
}

func (*MissingStackFileError) Error() string {
	return "A file listed in the runtime section is not in the repository."
}
func (e *MissingStackFileError) Unwrap() error { return e.Err }

func (e *MissingStackFileError) Refusal() (code, title, hint string) {
	return "factory_runtime_file_missing",
		"Le fichier « " + e.File + " » listé dans la section « runtime » n'est pas dans le dépôt « " + e.Repository + " »",
		"Ajoutez ce fichier au dépôt sur la branche principale, ou retirez-le de .awf/factory.json, puis relancez l'action."
}
