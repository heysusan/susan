package httpapi

import (
	"context"
	"errors"
	"net/http"
	"strings"

	"github.com/gplanchat/susan/internal/projects/application"
	"github.com/gplanchat/susan/internal/repoprep"
)

// PreparedFile is a file of a preparation, without its content.
type PreparedFile struct{ Path, Action string }

// Author is the person who confirms a preparation, as the sign-in names them.
type Author struct{ Name, Email string }

// Preparation is what the operator committed; Commit is empty when the repository lacked nothing.
type Preparation struct {
	Branch, Commit string
	Files          []PreparedFile
}

// RepositoryPreparer reads the readiness of a repository "owner/name" and has its preparation committed. Its errors carry a
// refusal (application.OperatorRefusal) for the person.
type RepositoryPreparer interface {
	Readiness(ctx context.Context, repository string) (branch string, result repoprep.Result, err error)
	Prepare(ctx context.Context, repository string, files []PreparedFile, author *Author) (Preparation, error)
}

// preparationError marks an error of the readiness or of the preparation, so that its refusal gives its problem.
type preparationError struct{ err error }

func (e *preparationError) Error() string {
	return "The readiness or the preparation of the repository failed."
}
func (e *preparationError) Unwrap() error { return e.err }

func (s *Server) GetRepositoryReadiness(ctx context.Context, req GetRepositoryReadinessRequestObject) (GetRepositoryReadinessResponseObject, error) {
	if s.Preparer == nil {
		return nil, &preparationError{err: &unavailableError{}}
	}
	repository := req.Owner + "/" + req.Repo
	branch, result, err := s.Preparer.Readiness(ctx, repository)
	if err != nil {
		return nil, &preparationError{err: err}
	}
	out := RepositoryReadiness{Repository: repository, Branch: branch, Ready: result.Ready(), Checks: []ReadinessCheck{}, Proposal: []ProposedFile{}}
	var ignored []string
	for _, c := range result.Checks {
		out.Checks = append(out.Checks, ReadinessCheck{Id: ReadinessCheckId(c.ID), Ok: c.OK, Detail: checkDetail(c), Manual: !c.OK && c.Manual()})
		if c.ID == repoprep.Gitignore {
			ignored = c.Missing
		}
	}
	for _, f := range result.Changes {
		out.Proposal = append(out.Proposal, ProposedFile{Path: f.Path, Action: ProposedFileAction(f.Action), Summary: changeSummary(f, ignored)})
	}
	return GetRepositoryReadiness200JSONResponse(out), nil
}

func (s *Server) PrepareRepository(ctx context.Context, req PrepareRepositoryRequestObject) (PrepareRepositoryResponseObject, error) {
	if req.Body == nil {
		return nil, &invalidBodyError{}
	}
	if s.Preparer == nil {
		return nil, &preparationError{err: &unavailableError{}}
	}
	files := make([]PreparedFile, 0, len(req.Body.Files))
	for _, f := range req.Body.Files {
		if !f.Action.Valid() || f.Path == "" {
			return nil, &invalidBodyError{}
		}
		files = append(files, PreparedFile{Path: f.Path, Action: string(f.Action)})
	}
	var author *Author
	if r, _ := ctx.Value(requestKey{}).(*http.Request); r != nil && s.Author != nil {
		author = s.Author(r)
	}
	got, err := s.Preparer.Prepare(ctx, req.Owner+"/"+req.Repo, files, author)
	if err != nil {
		return nil, &preparationError{err: err}
	}
	out := RepositoryPreparation{Branch: got.Branch, Committed: got.Commit != "", Commit: optional(got.Commit), Files: []PreparationFile{}}
	for _, f := range got.Files {
		out.Files = append(out.Files, PreparationFile{Path: f.Path, Action: PreparationFileAction(f.Action)})
	}
	if out.Committed {
		return PrepareRepository201JSONResponse(out), nil
	}
	return PrepareRepository200JSONResponse(out), nil
}

// unavailableError means the server was built without a preparer of repositories.
type unavailableError struct{}

func (*unavailableError) Error() string { return "The dashboard has no preparer of repositories." }

func (*unavailableError) Refusal() (code, title, hint string) {
	return "readiness_unavailable", "Le tableau de bord ne peut pas vérifier la préparation des dépôts",
		"Il n'a ni forge ni opérateur pour lire et préparer un dépôt. Vérifiez sa configuration, puis rechargez la page."
}

// preparationProblem gives the problem of an error of the readiness or of the preparation, from the code of its refusal.
func preparationProblem(err error) Problem {
	var refused application.OperatorRefusal
	code := ""
	if errors.As(err, &refused) {
		code, _, _ = refused.Refusal()
	}
	var p Problem
	switch code {
	case "repository_unreadable":
		p = problem(http.StatusNotFound, "repository-not-found", "Repository not found", ProblemCodeRepositoryNotFound,
			"The forge shows no such repository, or its default branch, to the account of the dashboard.")
	case "forge_access_denied", "forge_unreachable", "factory_runtime_file_too_large":
		p = problem(http.StatusBadGateway, "forge-unreachable", "Forge not read", ProblemCodeForgeUnreachable,
			"The dashboard could not read the repository on the forge. The refusal says why.")
	case "readiness_unavailable":
		p = problem(http.StatusServiceUnavailable, "readiness-unavailable", "Readiness unavailable", ProblemCodeReadinessUnavailable,
			"The dashboard does not know the current runner image of the cluster, or has no forge or operator.")
	case "preparation_outdated":
		p = problem(http.StatusConflict, "preparation-outdated", "Preparation outdated", ProblemCodePreparationOutdated,
			"The repository changed since its readiness was read. Nothing was committed: read the readiness again.")
	default:
		p = problem(http.StatusBadGateway, "preparation-refused", "Preparation refused", ProblemCodePreparationRefused,
			"The operator refused the preparation of the repository or did not answer. The refusal says why.")
	}
	withRefusal(&p, err)
	return p
}

// checkDetail is what a check found, for the person.
func checkDetail(c repoprep.Check) string {
	switch c.ID {
	case repoprep.FactoryRuntime:
		switch c.Problem {
		case repoprep.NoFactoryFile:
			return "Le dépôt n'a pas de fichier .awf/factory.json."
		case repoprep.InvalidFactory:
			return "Le fichier .awf/factory.json n'est pas un JSON valable. Corrigez-le à la main, par exemple avec jq . .awf/factory.json, puis rechargez la page."
		case repoprep.MissingStackFile:
			return "Le fichier « " + c.Value + " » listé dans la section « runtime » n'est pas dans le dépôt. Ajoutez-le, ou retirez-le de .awf/factory.json, puis rechargez la page."
		case repoprep.NoRuntime:
			return "Le fichier .awf/factory.json n'a pas de section « runtime » : le run ne peut pas cloner le dépôt."
		case repoprep.NoComposeFiles:
			return "La section « runtime » de .awf/factory.json ne liste aucun fichier Compose : le run ne peut pas cloner le dépôt."
		}
		return "La section « runtime » de .awf/factory.json liste sa stack Compose."
	case repoprep.RuntimeImage:
		switch c.Problem {
		case repoprep.InvalidFactory:
			return "L'image des runs ne peut pas être lue tant que .awf/factory.json n'est pas un JSON valable."
		case repoprep.NoImage:
			return "La section « runtime » ne nomme pas l'image des runs du cluster."
		case repoprep.StaleImage:
			return "L'image des runs « " + c.Value + " » n'est pas celle de la version courante du cluster : une image ancienne peut masquer les erreurs de l'agent."
		}
		return "L'image des runs est celle de la version courante du cluster."
	case repoprep.OpenSpec:
		if !c.OK {
			return "OpenSpec n'est pas initialisé : il manque " + strings.Join(c.Missing, ", ") + "."
		}
		return "OpenSpec est initialisé."
	case repoprep.Languages:
		if !c.OK {
			return "Le dépôt n'a pas de registre des langages (.awf/languages.yaml) : l'application d'un change ne sait pas classer ses tâches."
		}
		return "Le registre des langages .awf/languages.yaml existe."
	default:
		if !c.OK {
			return "Le fichier .gitignore n'ignore pas " + strings.Join(c.Missing, " ni ") + " : la vérification de périmètre du cycle prendrait l'état des workflows pour des changements hors du change."
		}
		return "Le fichier .gitignore ignore l'état et les packs des workflows."
	}
}

// changeSummary is what the commit does to a file, in one line.
func changeSummary(c repoprep.Change, ignored []string) string {
	switch c.Reason {
	case repoprep.FactoryCreated:
		return "Crée le fichier avec une section « runtime » : la stack minimale et l'image courante des runs."
	case repoprep.RuntimeAdded:
		return "Ajoute la stack et l'image courante des runs à la section « runtime », sans toucher aux autres clés."
	case repoprep.ImageUpdated:
		return "Remplace l'image des runs par celle de la version courante du cluster ; le reste du fichier ne change pas."
	case repoprep.StackCreated:
		return "Crée la stack minimale : un service tools (busybox, utilisateur 65534) où les étapes peuvent lancer sh."
	case repoprep.OpenSpecConfigured:
		return "Crée la configuration d'OpenSpec (schema: spec-driven)."
	case repoprep.DirectoryKept:
		return "Crée le dossier " + strings.TrimSuffix(c.Path, ".gitkeep") + " d'OpenSpec, vide."
	case repoprep.LanguagesCreated:
		return "Crée le registre avec les seules familles libres docs et stack ; ajoutez ensuite les langages du projet."
	case repoprep.GitignoreCreated:
		return "Crée le fichier avec " + strings.Join(ignored, " et ") + "."
	default:
		return "Ajoute " + strings.Join(ignored, " et ") + " à la fin du fichier."
	}
}
