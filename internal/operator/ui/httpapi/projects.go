package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"sort"

	"github.com/gplanchat/susan/internal/operator/application"
	"github.com/gplanchat/susan/internal/operator/domain"
)

// ProjectPreparer prepares a project; the application's Preparer is one.
type ProjectPreparer interface {
	Prepare(ctx context.Context, req application.PrepareProject) (*domain.Preparation, error)
}

// CredentialRotator replaces the credentials of a prepared project; the application's Preparer is one.
type CredentialRotator interface {
	Rotate(ctx context.Context, req application.RotateCredentials) error
}

// adminDisabledError means the operator has no admin token: the project routes are off.
type adminDisabledError struct{}

func (*adminDisabledError) Error() string {
	return "The project routes are off: the operator has no admin token."
}

type preparationRequest struct {
	Name       string `json:"name"`
	Repository string `json:"repository,omitempty"`
	APIKey     string `json:"api_key,omitempty"`
	OAuthToken string `json:"oauth_token,omitempty"`
}

type preparationStepJSON struct {
	Step   string `json:"step"`
	Status string `json:"status"`
	Cause  string `json:"cause,omitempty"`
}

type preparationJSON struct {
	Project string                `json:"project"`
	Ready   bool                  `json:"ready"`
	Steps   []preparationStepJSON `json:"steps"`
}

// prepare runs the preparation of a project. Its own guard is the admin token, never the token of the runs; the key of
// the model in the body is never logged nor sent back.
func (h *handler) prepare(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if h.opts.Admin == nil || h.opts.Projects == nil {
		h.failProject(w, &adminDisabledError{})
		return
	}
	if err := h.opts.Admin.Allow(r); err != nil {
		h.fail(w, err)
		return
	}
	var body preparationRequest
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxBody))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&body); err != nil {
		h.failProject(w, &badBodyError{})
		return
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		h.failProject(w, &badBodyError{})
		return
	}
	prep, err := h.opts.Projects.Prepare(r.Context(), application.PrepareProject{Name: body.Name, Repository: body.Repository, APIKey: body.APIKey, OAuthToken: body.OAuthToken})
	if err != nil {
		h.failProject(w, err)
		return
	}
	out := preparationJSON{Project: string(prep.Project()), Ready: prep.Ready(), Steps: []preparationStepJSON{}}
	for _, s := range prep.Steps() {
		out.Steps = append(out.Steps, preparationStepJSON{Step: string(s.Step), Status: string(s.Status), Cause: s.Cause})
	}
	h.write(w, http.StatusOK, out)
}

func (h *handler) failProject(w http.ResponseWriter, err error) {
	var (
		disabled *adminDisabledError
		name     *domain.InvalidProjectNameError
		reserved *domain.ReservedProjectNameError
		foreign  *application.ForeignNamespaceError
		repo     *domain.InvalidRepositoryError
		unknown  *application.RepositoryUnknownError
		external *application.RepositoryExternalError
		conflict *application.RepositoryConflictError
		both     *application.ModelCredentialsConflictError
		forge    *application.ForgeStatusError
		body     *badBodyError
		setupOff *application.RepositorySetupDisabledError
		outdated *application.PreparationOutdatedError
		author   *application.InvalidAuthorError
		files    *badFilesBodyError
		branch   *application.DefaultBranchProtectedError
		pulls    *application.PullRequestsDisabledError
		badPull  *application.InvalidPullRequestError
		missing  *application.BranchMissingError
		nothing  *application.NothingToMergeError
	)
	var status int
	var code, title, hint string
	switch {
	case errors.As(err, &disabled):
		status, code = http.StatusServiceUnavailable, "admin_disabled"
		title = "La préparation des projets est désactivée sur cet opérateur"
		hint = "L'opérateur n'a pas de jeton d'administration : posez NEXUS_OPERATOR_ADMIN_TOKEN_FILE (Secret nexus-operator-admin-token du chart), puis redémarrez-le."
	case errors.As(err, &name):
		status, code = http.StatusUnprocessableEntity, "project_name_invalid"
		title = fmt.Sprintf("Le nom « %s » ne peut pas nommer un projet", name.Name)
		hint = "Un nom de projet ne contient que des minuscules, des chiffres et des tirets, sans tiret en tête ni en queue, 63 caractères au plus."
	case errors.As(err, &reserved):
		status, code = http.StatusUnprocessableEntity, "project_name_reserved"
		title = fmt.Sprintf("Le nom « %s » est réservé à Kubernetes ou à la plateforme", reserved.Name)
		hint = "Choisissez un nom qui n'est ni default, ni observability, cert-manager, kueue-system, container-registry, ingress, metallb-system, et qui ne commence ni par kube-, ni par microk8s-, ni par nexus-, ni par prj- (réservé aux projets créés depuis un dépôt). Rien n'a été modifié."
	case errors.As(err, &foreign):
		status, code = http.StatusConflict, "namespace_foreign"
		title = fmt.Sprintf("Le namespace « %s » existe et n'est pas un projet nexus", foreign.Namespace)
		hint = "Choisissez un autre nom : l'opérateur ne prend pas un namespace qu'il n'a pas créé. Rien n'a été modifié."
	case errors.As(err, &repo):
		status, code = http.StatusUnprocessableEntity, "repository_invalid"
		title = fmt.Sprintf("Le dépôt « %s » n'a pas une forme acceptée", repo.Repository)
		hint = "Nommez le dépôt sous l'une de ces formes : propriétaire/dépôt pour le Forgejo du cluster, github.com:propriétaire/dépôt ou gitlab.com:propriétaire/dépôt pour une forge externe. Rien n'a été créé."
	case errors.As(err, &unknown):
		status, code = http.StatusNotFound, "repository_unknown"
		title = fmt.Sprintf("Le dépôt %s n'existe pas sur la forge du cluster", unknown.Repository)
		hint = "Vérifiez son nom ; rien n'a été créé."
	case errors.As(err, &external):
		status, code = http.StatusUnprocessableEntity, "repository_external"
		title = fmt.Sprintf("Le dépôt « %s » est sur une forge externe", external.Repository)
		hint = "Seul un dépôt du Forgejo du cluster devient un projet à son premier run. Pour un dépôt de GitHub ou de GitLab, préparez le projet avec nexusadm project create. Rien n'a été créé."
	case errors.As(err, &conflict):
		status, code = http.StatusConflict, "repository_conflict"
		title = fmt.Sprintf("Le projet « %s » a déjà le dépôt « %s »", conflict.Project, conflict.Recorded)
		hint = "Relancez la commande sans --repository pour garder ce dépôt. Si la ressource Project du projet a été modifiée à la main, remettez le dépôt du projet dans son champ spec.repository, puis relancez. Rien n'a été modifié."
	case errors.As(err, &both):
		status, code = http.StatusUnprocessableEntity, "model_credentials_conflict"
		title = "La demande porte à la fois une clé du modèle et un jeton OAuth de Claude Code"
		hint = "Donnez l'un ou l'autre : « api_key » pour une clé de l'API, « oauth_token » pour un jeton de claude setup-token. Rien n'a été modifié."
	case errors.As(err, &forge):
		status, code = http.StatusBadGateway, "forge_refused"
		title = fmt.Sprintf("Forgejo a répondu %d à l'appel « %s » de l'opérateur", forge.Status, forge.Call)
		hint = "Avec 401 ou 403, le jeton d'administration de l'opérateur est révoqué ou n'a pas une portée (write:admin, write:repository, read:user) : vérifiez le jeton du Secret nexus-operator-forge. Sinon, consultez le journal du pod Forgejo. Puis relancez la demande."
	case errors.As(err, &setupOff):
		status, code = http.StatusServiceUnavailable, "repository_setup_disabled"
		title = "La préparation des dépôts est désactivée sur cet opérateur"
		hint = "L'opérateur n'a pas de jeton d'administration de la forge (Secret nexus-operator-forge) ou ne connaît pas l'image courante des runs (NEXUS_OPERATOR_RUNNER_IMAGE, posée par le chart). Mettez à jour la release du chart, puis relancez. Rien n'a été modifié."
	case errors.As(err, &outdated):
		status, code = http.StatusConflict, "preparation_outdated"
		title = "Le dépôt a changé depuis la lecture de sa préparation"
		hint = "Les fichiers à committer ne sont plus ceux que vous avez vus : relisez la préparation du dépôt, vérifiez la nouvelle liste, puis committez-la. Rien n'a été modifié."
	case errors.As(err, &branch):
		status, code = http.StatusConflict, "branch_protected"
		title = fmt.Sprintf("La forge a refusé le commit sur la branche %s du dépôt %s", branch.Branch, branch.Repository)
		hint = "Une protection de la branche empêche le compte de l'opérateur d'y pousser. Autorisez ce compte à pousser sur la branche dans les réglages du dépôt sur Forgejo, ou committez vous-même les fichiers listés, puis rechargez la page. Rien n'a été committé."
	case errors.As(err, &author):
		status, code = http.StatusUnprocessableEntity, "author_invalid"
		title = "L'auteur du commit n'a pas de nom ou d'adresse valable"
		hint = "Donnez un nom et une adresse électronique sans retour à la ligne ni chevron, ou omettez « author » : le compte de l'opérateur signe alors le commit. Rien n'a été modifié."
	case errors.As(err, &files):
		status, code = http.StatusBadRequest, "input_invalid"
		title, hint = "La demande n'est pas le document JSON attendu", "Envoyez un objet avec « files », la liste des fichiers vus (« path » et « action », sans contenu), et au besoin « author » (« name » et « email »). Rien n'a été modifié."
	case errors.As(err, &pulls):
		status, code = http.StatusServiceUnavailable, "pull_requests_disabled"
		title = "L'ouverture des pull requests est désactivée sur cet opérateur"
		hint = "L'opérateur n'a pas de jeton d'administration de la forge (Secret nexus-operator-forge). Mettez à jour la release du chart, puis relancez. Aucune pull request n'a été ouverte."
	case errors.As(err, &badPull):
		status, code = http.StatusBadRequest, "input_invalid"
		title = "La demande n'est pas le document JSON attendu"
		hint = "Envoyez un objet avec « head », la branche à fusionner, et « change », le nom du change (minuscules, chiffres et tirets), et au besoin « base », « item » et « link ». Aucune pull request n'a été ouverte."
	case errors.As(err, &missing):
		status, code = http.StatusNotFound, "branch_missing"
		title = fmt.Sprintf("Le dépôt %s n'a pas de branche %s", missing.Repository, missing.Branch)
		hint = "La branche a peut-être été supprimée ou fusionnée depuis le dernier affichage. Rechargez la page pour voir l'état de la carte. Aucune pull request n'a été ouverte."
	case errors.As(err, &nothing):
		status, code = http.StatusConflict, "nothing_to_merge"
		title = fmt.Sprintf("La branche %s n'a aucun commit absent de %s", nothing.Head, nothing.Base)
		hint = "La branche est peut-être déjà fusionnée. Rechargez la page pour voir l'état de la carte. Aucune pull request n'a été ouverte."
	case errors.As(err, &body):
		status, code = http.StatusBadRequest, "input_invalid"
		title, hint = "La demande n'est pas le document JSON attendu", "Envoyez un objet avec « name », et au besoin « repository », et « api_key » ou « oauth_token », de 1 Mo au plus."
	default:
		h.fail(w, err)
		return
	}
	var out errorBody
	out.Error.Code, out.Error.Title, out.Error.Hint = code, title, hint
	h.write(w, status, out)
}

type rotationRequest struct {
	APIKey     string `json:"api_key,omitempty"`
	OAuthToken string `json:"oauth_token,omitempty"`
}

// rotate replaces the token of the forge of a project, and its key of the model when the body gives one. Same guard as the
// preparation; the key is never logged nor sent back.
func (h *handler) rotate(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	rotator, ok := h.opts.Projects.(CredentialRotator)
	if h.opts.Admin == nil || !ok {
		h.failProject(w, &adminDisabledError{})
		return
	}
	if err := h.opts.Admin.Allow(r); err != nil {
		h.fail(w, err)
		return
	}
	var body rotationRequest
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxBody))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&body); err != nil && !errors.Is(err, io.EOF) {
		h.failProject(w, &badBodyError{})
		return
	}
	if err := rotator.Rotate(r.Context(), application.RotateCredentials{Name: r.PathValue("name"), APIKey: body.APIKey, OAuthToken: body.OAuthToken}); err != nil {
		h.failProject(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

type projectEntryJSON struct {
	Name       string `json:"name"`
	Repository string `json:"repository,omitempty"`
	// FullName is the full name of the repository the registry annotates on a project created from its repository; absent
	// for a project recorded before the annotation, whose repository is the recorded one.
	FullName string `json:"full_name,omitempty"`
	// Gated says whether only the gate account merges into the default branch of the project; absent when the operator
	// has no gate projects.
	Gated *bool `json:"gated,omitempty"`
}

type projectListJSON struct {
	Projects []projectEntryJSON `json:"projects"`
}

// listProjects answers the projects of the operator, sorted by name, under the token of the runs.
func (h *handler) listProjects(w http.ResponseWriter, r *http.Request) {
	if h.opts.ProjectList == nil {
		var out errorBody
		out.Error.Code = "project_list_off"
		out.Error.Title = "La liste des projets n'est pas disponible sur cet opérateur"
		out.Error.Hint = "L'opérateur n'a pas de source de projets : vérifiez sa configuration, puis redémarrez-le."
		h.write(w, http.StatusServiceUnavailable, out)
		return
	}
	projects, err := h.opts.ProjectList.Projects(r.Context())
	if err != nil {
		h.fail(w, err)
		return
	}
	sort.Slice(projects, func(i, j int) bool { return projects[i].Name < projects[j].Name })
	out := projectListJSON{Projects: make([]projectEntryJSON, 0, len(projects))}
	for _, p := range projects {
		entry := projectEntryJSON{Name: p.Name, Repository: p.Repository, FullName: p.FullName}
		if len(h.opts.GateProjects) > 0 {
			gated := slices.Contains(h.opts.GateProjects, domain.ProjectID(p.Name))
			entry.Gated = &gated
		}
		out.Projects = append(out.Projects, entry)
	}
	h.write(w, http.StatusOK, out)
}

// RepositoryPreparer prepares the project of a repository of the forge of the cluster; the application's Preparer is one.
type RepositoryPreparer interface {
	PrepareRepository(ctx context.Context, repository string) (application.PreparedRepository, error)
}

type repositoryStepJSON struct {
	Name   string `json:"name"`
	Status string `json:"status"`
	Cause  string `json:"cause,omitempty"`
}

type repositoryProjectJSON struct {
	Project    string               `json:"project"`
	Repository string               `json:"repository"`
	Ready      bool                 `json:"ready"`
	Steps      []repositoryStepJSON `json:"steps"`
}

// allowRepository accepts the token of the runs, which the dashboard holds and presents to trigger the first run of a
// repository, and the admin token.
func (h *handler) allowRepository(r *http.Request) error {
	if h.guard.Allow(r) == nil {
		return nil
	}
	if h.opts.Admin != nil && h.opts.Admin.Allow(r) == nil {
		return nil
	}
	return &UnauthorizedError{}
}

// prepareRepository makes a repository of the forge of the cluster a project at its first call, and resumes its
// preparation at the next ones: 201 for a project this call recorded, 200 for an existing one, 409 project_not_ready
// with the failed step and its cause.
func (h *handler) prepareRepository(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if err := h.allowRepository(r); err != nil {
		h.fail(w, err)
		return
	}
	preparer, ok := h.opts.Projects.(RepositoryPreparer)
	if h.opts.Admin == nil || !ok {
		h.failProject(w, &adminDisabledError{})
		return
	}
	got, err := preparer.PrepareRepository(r.Context(), r.PathValue("owner")+"/"+r.PathValue("repo"))
	if err != nil {
		h.failProject(w, err)
		return
	}
	prep := got.Preparation
	if !prep.Ready() {
		var out errorBody
		out.Error.Code, out.Error.Project = "project_not_ready", string(prep.Project())
		for _, s := range prep.Steps() {
			if s.Status == domain.ProjectStepFailed {
				out.Error.Step, out.Error.Cause = string(s.Step), s.Cause
				break
			}
		}
		out.Error.Title = fmt.Sprintf("La préparation du projet a échoué à l'étape %s", out.Error.Step)
		out.Error.Hint = fmt.Sprintf("Relancez l'action pour reprendre : le projet %s reste enregistré pour ce dépôt et les étapes déjà faites sont gardées.", prep.Project())
		h.write(w, http.StatusConflict, out)
		return
	}
	out := repositoryProjectJSON{Project: string(prep.Project()), Repository: got.Repository, Ready: true, Steps: []repositoryStepJSON{}}
	for _, s := range prep.Steps() {
		out.Steps = append(out.Steps, repositoryStepJSON{Name: string(s.Step), Status: string(s.Status), Cause: s.Cause})
	}
	status := http.StatusOK
	if got.Created {
		status = http.StatusCreated
	}
	h.write(w, status, out)
}

// RepositoryFilesPreparer commits what a repository lacks to follow the change cycle; the application's Preparer is one.
type RepositoryFilesPreparer interface {
	PrepareFiles(ctx context.Context, repository string, requested []application.RequestedFile, author *application.Identity) (application.PreparedFiles, error)
}

type preparationFileJSON struct {
	Path   string `json:"path"`
	Action string `json:"action"`
}

type identityJSON struct {
	Name  string `json:"name"`
	Email string `json:"email"`
}

type filesRequestJSON struct {
	Files  []preparationFileJSON `json:"files"`
	Author *identityJSON         `json:"author,omitempty"`
}

type filesResultJSON struct {
	Repository string                `json:"repository"`
	Branch     string                `json:"branch"`
	Committed  bool                  `json:"committed"`
	Commit     string                `json:"commit,omitempty"`
	Files      []preparationFileJSON `json:"files"`
}

// prepareFiles commits the preparation of a repository for the change cycle: the body lists the files the caller saw, never
// their content, which the operator computes again from the forge. 201 for a commit, 200 when the repository lacked nothing.
func (h *handler) prepareFiles(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if err := h.allowRepository(r); err != nil {
		h.fail(w, err)
		return
	}
	preparer, ok := h.opts.Projects.(RepositoryFilesPreparer)
	if !ok {
		h.failProject(w, &application.RepositorySetupDisabledError{})
		return
	}
	var body filesRequestJSON
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxBody))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&body); err != nil {
		h.failProject(w, &badFilesBodyError{})
		return
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		h.failProject(w, &badFilesBodyError{})
		return
	}
	requested := make([]application.RequestedFile, 0, len(body.Files))
	for _, f := range body.Files {
		requested = append(requested, application.RequestedFile{Path: f.Path, Action: f.Action})
	}
	var author *application.Identity
	if body.Author != nil {
		author = &application.Identity{Name: body.Author.Name, Email: body.Author.Email}
	}
	got, err := preparer.PrepareFiles(r.Context(), r.PathValue("owner")+"/"+r.PathValue("repo"), requested, author)
	if err != nil {
		h.failProject(w, err)
		return
	}
	out := filesResultJSON{Repository: got.Repository, Branch: got.Branch, Committed: got.Commit != "", Commit: got.Commit, Files: []preparationFileJSON{}}
	for _, f := range got.Files {
		out.Files = append(out.Files, preparationFileJSON{Path: f.Path, Action: f.Action})
	}
	status := http.StatusOK
	if out.Committed {
		status = http.StatusCreated
	}
	h.write(w, status, out)
}

// badFilesBodyError means the body of a preparation of files is not the expected document.
type badFilesBodyError struct{}

func (*badFilesBodyError) Error() string {
	return "The body of the preparation is not the expected JSON document."
}

// PullRequestOpener opens the pull request of a build branch; the application's Preparer is one.
type PullRequestOpener interface {
	OpenPullRequest(ctx context.Context, req application.PullRequestRequest) (application.OpenedPullRequest, error)
}

type pullRequestRequestJSON struct {
	Head   string `json:"head"`
	Base   string `json:"base,omitempty"`
	Change string `json:"change"`
	Item   string `json:"item,omitempty"`
	Link   string `json:"link,omitempty"`
}

type pullRequestJSON struct {
	Number  int    `json:"number"`
	URL     string `json:"url"`
	Created bool   `json:"created"`
}

// openPullRequest opens the pull request of a build branch as the account of the operator: 201 for a pull request this call
// opened, 200 for the one already open. Same guard as the preparation of a repository.
func (h *handler) openPullRequest(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if err := h.allowRepository(r); err != nil {
		h.fail(w, err)
		return
	}
	opener, ok := h.opts.Projects.(PullRequestOpener)
	if !ok {
		h.failProject(w, &application.PullRequestsDisabledError{})
		return
	}
	var body pullRequestRequestJSON
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxBody))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&body); err != nil {
		h.failProject(w, &application.InvalidPullRequestError{})
		return
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		h.failProject(w, &application.InvalidPullRequestError{})
		return
	}
	got, err := opener.OpenPullRequest(r.Context(), application.PullRequestRequest{
		Repository: r.PathValue("owner") + "/" + r.PathValue("repo"), Head: body.Head, Base: body.Base,
		Change: body.Change, Item: body.Item, Link: body.Link,
	})
	if err != nil {
		h.failProject(w, err)
		return
	}
	status := http.StatusOK
	if got.Created {
		status = http.StatusCreated
	}
	h.write(w, status, pullRequestJSON{Number: got.Number, URL: got.URL, Created: got.Created})
}
