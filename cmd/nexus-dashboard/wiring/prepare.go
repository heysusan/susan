package wiring

import (
	"context"
	"log/slog"

	projapp "github.com/gplanchat/susan/internal/projects/application"
)

// RepositoryPreparer makes a repository of the forge of the cluster a project of the operator, or resumes the preparation of
// its project, and gives the name of that project (prj-…). Its errors are the refusals of this file.
type RepositoryPreparer interface {
	PrepareRepository(ctx context.Context, repository string) (project string, err error)
}

// ProjectDirectory is what the starter reads of the projects of the operator: *projapp.ProjectDirectory is one.
type ProjectDirectory interface {
	Loaded() bool
	Repository(project string) (string, bool)
	ProjectOf(repository string) (string, bool)
	Refresh(ctx context.Context) error
}

var _ ProjectDirectory = (*projapp.ProjectDirectory)(nil)

// clusterProject gives the project of the operator a run of ref goes to. A project name goes as is. A repository "owner/name"
// goes to the project that holds it; when none does yet, its project is prepared and the directory read again, so that the
// stack of the run is read from the repository of the new project.
func (s Starter) clusterProject(ctx context.Context, ref string) (string, error) {
	if s.Projects == nil || s.Preparer == nil || !projapp.IsRepositoryName(ref) {
		return ref, nil
	}
	if !s.Projects.Loaded() {
		return "", &ProjectDirectoryNotLoadedError{Project: ref}
	}
	if _, ok := s.Projects.Repository(ref); ok {
		return ref, nil
	}
	if project, ok := s.Projects.ProjectOf(ref); ok {
		return project, nil
	}
	project, err := s.Preparer.PrepareRepository(ctx, ref)
	if err != nil {
		return "", err
	}
	if err := s.Projects.Refresh(ctx); err != nil {
		return "", &ProjectNotListedError{Repository: ref, Project: project, Err: err}
	}
	if _, ok := s.Projects.Repository(project); !ok {
		return "", &ProjectNotListedError{Repository: ref, Project: project}
	}
	if s.Log != nil {
		s.Log.InfoContext(ctx, "the project of a repository was prepared at its first run", "repository", ref, "project", project)
	}
	return project, nil
}

// The errors of the preparation are refusals for the person who starts the run: the board shows their title and hint.
var (
	_ projapp.OperatorRefusal = (*RepositoryUnknownError)(nil)
	_ projapp.OperatorRefusal = (*RepositoryExternalError)(nil)
	_ projapp.OperatorRefusal = (*RepositoryInvalidError)(nil)
	_ projapp.OperatorRefusal = (*ProjectNotReadyError)(nil)
	_ projapp.OperatorRefusal = (*ProjectForgeRefusedError)(nil)
	_ projapp.OperatorRefusal = (*ProjectPreparationDisabledError)(nil)
	_ projapp.OperatorRefusal = (*ProjectPreparationUnansweredError)(nil)
	_ projapp.OperatorRefusal = (*ProjectNotListedError)(nil)
)

// RepositoryUnknownError means the forge of the cluster has no such repository (repository_unknown); nothing was created.
type RepositoryUnknownError struct {
	Repository string
	Err        error
}

func (*RepositoryUnknownError) Error() string {
	return "The repository does not exist on the forge of the cluster."
}
func (e *RepositoryUnknownError) Unwrap() error { return e.Err }

func (e *RepositoryUnknownError) Refusal() (code, title, hint string) {
	return "repository_unknown",
		"Le dépôt « " + e.Repository + " » n'existe pas sur la forge du cluster",
		"Vérifiez le dépôt attribué à cette carte, ou créez-le sur Forgejo, puis relancez l'action. Aucun projet n'a été créé."
}

// RepositoryExternalError means the repository is on an external forge (repository_external): only a repository of the forge
// of the cluster becomes a project at its first run.
type RepositoryExternalError struct {
	Repository string
	Err        error
}

func (*RepositoryExternalError) Error() string   { return "The repository is on an external forge." }
func (e *RepositoryExternalError) Unwrap() error { return e.Err }

func (e *RepositoryExternalError) Refusal() (code, title, hint string) {
	return "repository_external",
		"Le dépôt « " + e.Repository + " » est sur une forge externe",
		"Seul un dépôt du Forgejo du cluster devient un projet à son premier run. Pour un dépôt de GitHub ou de GitLab, préparez le projet avec nexusadm project create, puis relancez l'action. Aucun projet n'a été créé."
}

// RepositoryInvalidError means the operator does not take the name of the repository (repository_invalid).
type RepositoryInvalidError struct {
	Repository string
	Err        error
}

func (*RepositoryInvalidError) Error() string {
	return "The name of the repository has a shape the operator does not take."
}
func (e *RepositoryInvalidError) Unwrap() error { return e.Err }

func (e *RepositoryInvalidError) Refusal() (code, title, hint string) {
	return "repository_invalid",
		"Le dépôt « " + e.Repository + " » n'a pas une forme acceptée",
		"Attribuez à cette carte un dépôt du Forgejo du cluster, de la forme propriétaire/dépôt, puis relancez l'action. Aucun projet n'a été créé."
}

// ProjectNotReadyError means a step of the preparation failed (project_not_ready): Project stays recorded for the repository,
// Step is the failed step and Cause what the operator said of it. The cause goes to the log, not to the board.
type ProjectNotReadyError struct {
	Repository, Project, Step, Cause string
	Err                              error
}

func (*ProjectNotReadyError) Error() string {
	return "A step of the preparation of the project failed."
}
func (e *ProjectNotReadyError) Unwrap() error { return e.Err }

func (e *ProjectNotReadyError) Refusal() (code, title, hint string) {
	title = "La préparation du projet du dépôt « " + e.Repository + " » a échoué"
	if e.Step != "" {
		title += " à l'étape " + e.Step
	}
	return "project_not_ready", title,
		"Le projet " + e.Project + " reste enregistré pour ce dépôt et les étapes déjà faites sont gardées. Relancez l'action pour reprendre la préparation ; si la même étape échoue encore, sa cause est dans le journal du tableau de bord."
}

// LogValue gives the log the failed step and its cause: the message stays fixed.
func (e *ProjectNotReadyError) LogValue() slog.Value {
	return slog.GroupValue(slog.String("msg", e.Error()), slog.String("repository", e.Repository), slog.String("project", e.Project),
		slog.String("step", e.Step), slog.String("cause", e.Cause))
}

// ProjectForgeRefusedError means Forgejo answered a call of the preparation with an unexpected status (forge_refused); the
// cause carries the call and the status the operator named.
type ProjectForgeRefusedError struct {
	Repository string
	Err        error
}

func (*ProjectForgeRefusedError) Error() string {
	return "The forge answered a call of the preparation of the project with an error."
}
func (e *ProjectForgeRefusedError) Unwrap() error { return e.Err }

func (e *ProjectForgeRefusedError) Refusal() (code, title, hint string) {
	return "forge_refused",
		"Forgejo a répondu par une erreur pendant la préparation du projet du dépôt « " + e.Repository + " »",
		"L'appel et le statut sont dans le journal du tableau de bord. Avec 401 ou 403, le jeton d'administration de l'opérateur est révoqué ou n'a pas toutes ses portées : vérifiez le Secret nexus-operator-forge. Relancez ensuite l'action. Aucun run n'a été lancé."
}

// ProjectPreparationDisabledError means the operator prepares no project (admin_disabled): it has no admin token, or runs
// with the docker engine.
type ProjectPreparationDisabledError struct {
	Repository string
	Err        error
}

func (*ProjectPreparationDisabledError) Error() string {
	return "The preparation of the projects is disabled on the operator."
}
func (e *ProjectPreparationDisabledError) Unwrap() error { return e.Err }

func (e *ProjectPreparationDisabledError) Refusal() (code, title, hint string) {
	return "admin_disabled",
		"La préparation automatique des projets est désactivée sur ce cluster",
		"Le dépôt « " + e.Repository + " » n'a pas encore de projet, et l'opérateur n'a pas de jeton d'administration pour le créer. Préparez le projet avec nexusadm project create, ou posez NEXUS_OPERATOR_ADMIN_TOKEN_FILE sur l'opérateur et redémarrez-le, puis relancez l'action."
}

// ProjectPreparationUnansweredError means the operator did not answer the preparation in time, or could not be reached; the
// cause says how.
type ProjectPreparationUnansweredError struct {
	Repository string
	Err        error
}

func (*ProjectPreparationUnansweredError) Error() string {
	return "The operator did not answer the preparation of the project."
}
func (e *ProjectPreparationUnansweredError) Unwrap() error { return e.Err }

func (e *ProjectPreparationUnansweredError) Refusal() (code, title, hint string) {
	return "project_preparation_unanswered",
		"L'opérateur n'a pas répondu à la préparation du projet du dépôt « " + e.Repository + " »",
		"La préparation prend plus longtemps que prévu ; relancez l'action dans une minute. Aucun run n'a été lancé. Si le message revient, vérifiez que l'opérateur répond."
}

// ProjectNotListedError means the project was prepared but the dashboard does not list it yet: the list of the projects could
// not be read again (the cause), or does not hold it. The run would start without its clone.
type ProjectNotListedError struct {
	Repository, Project string
	Err                 error
}

func (*ProjectNotListedError) Error() string {
	return "The prepared project is not in the directory of the projects yet."
}
func (e *ProjectNotListedError) Unwrap() error { return e.Err }

func (e *ProjectNotListedError) Refusal() (code, title, hint string) {
	return "project_not_listed",
		"Le projet " + e.Project + " du dépôt « " + e.Repository + " » est prêt, mais le tableau de bord ne le voit pas encore",
		"Le tableau de bord n'a pas pu relire la liste des projets de l'opérateur, et le run a besoin du dépôt du projet pour le cloner. Aucun run n'a été lancé. Relancez l'action dans quelques secondes : le projet reste enregistré pour ce dépôt."
}
