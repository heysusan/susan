package application

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"slices"

	"github.com/gplanchat/susan/internal/operator/domain"
)

// ProjectCluster is the cluster side of the preparation of a project. Ensure does one step of the cluster (namespace,
// queue, policy, role, certificate) and is idempotent. Missing and WriteCredentials read and write the credentials Secret
// of the project: Missing never reads a value out, WriteCredentials merges the given keys into the Secret, removes those
// whose value is empty, and records the source of the credential of the model when source is not empty.
type ProjectCluster interface {
	Namespace(ctx context.Context, project domain.ProjectID) (exists, marked bool, err error)
	// Repository reads the repository recorded for the project.
	Repository(ctx context.Context, project domain.ProjectID) (repository string, found bool, err error)
	// RecordRepository records the repository of the project and returns the recorded one: the one already recorded, by
	// another preparation, when there is one.
	RecordRepository(ctx context.Context, project domain.ProjectID, repository string) (recorded string, err error)
	// FindByRepository finds the project that records the repository, compared without regard to case as Forgejo does.
	FindByRepository(ctx context.Context, repository string) (project domain.ProjectID, found bool, err error)
	Ensure(ctx context.Context, project domain.ProjectID, step domain.ProjectStep) error
	Missing(ctx context.Context, project domain.ProjectID) ([]string, error)
	WriteCredentials(ctx context.Context, project domain.ProjectID, values map[string]string, source string) error
}

// Forge administers the forge for a project: its service account, collaborator of the repository, and the token of that
// account. IssueToken returns a new token and drops the former tokens of the account; the caller writes it into the Secret
// and nowhere else.
type Forge interface {
	// Repository reads a repository "owner/name" of the forge and returns its full name as the forge writes it; found is
	// false when the forge holds none.
	Repository(ctx context.Context, repository string) (fullName string, found bool, err error)
	EnsureAccount(ctx context.Context, user string) error
	AddCollaborator(ctx context.Context, repository, user string) error
	// DefaultBranch reads the default branch of a repository "owner/name" of the forge.
	DefaultBranch(ctx context.Context, repository string) (string, error)
	// ProtectBranch protects a branch of a repository: merger alone merges into it, nobody pushes to it.
	ProtectBranch(ctx context.Context, repository, branch, merger string) error
	IssueToken(ctx context.Context, user string) (string, error)
}

// PrepareProject asks for the preparation of a project. Repository is owner/name on the forge of the cluster, or
// github.com:owner/name or gitlab.com:owner/name; empty: the recorded repository, or else Owner of the Preparer and the
// name of the project. APIKey is the key of the model, which becomes the key of the project; empty: the Secret keeps the key
// it holds, or else receives the key of the cluster.
type PrepareProject struct {
	Name       string
	Repository string
	APIKey     string
	OAuthToken string // OAuth token of Claude Code, in place of APIKey; never both
}

// Preparer prepares the projects: the cluster side, the forge account and the credentials Secret.
type Preparer struct {
	Cluster ProjectCluster
	Forge   Forge
	Owner   string       // owner of the repository of a project whose request names none
	Log     *slog.Logger // nil: the failed steps are not logged
	// ClusterKey is the key of the model the projects without a key of their own receive; nil: there is none.
	ClusterKey ClusterModelCredential
	// Setup plans and commits the preparation of a repository for the change cycle; nil: it is off.
	Setup RepositorySetup
	// PullRequests opens the pull requests of build branches; nil: it is off.
	PullRequests PullRequestForge
	// Random is the source of the attributed project ids; nil: crypto/rand.
	Random io.Reader
	// GateProjects are the projects whose default branch only GateAccount merges into.
	GateProjects []domain.ProjectID

	locks repositoryLocks
}

// ForgeUser is the service account of the forge for a project.
func ForgeUser(project domain.ProjectID) string { return "nexus-" + string(project) }

// ForgeEmail is the address of a service account of the forge, also the identity of the commits of the runs of its project.
// The domain .invalid receives no mail.
func ForgeEmail(user string) string { return user + "@nexus.invalid" }

// Prepare runs the steps of the preparation in order and stops at the first one that fails, whose cause the returned
// preparation holds. A done step is done again on the next call, which completes what is missing: every step is
// idempotent. An invalid name, a foreign namespace, an invalid repository or a repository other than the recorded one is
// an error, and nothing is done.
func (p *Preparer) Prepare(ctx context.Context, req PrepareProject) (*domain.Preparation, error) {
	project, err := domain.NewProjectName(req.Name)
	if err != nil {
		return nil, err
	}
	if domain.HasAttributedPrefix(req.Name) {
		// An attributed project is resumed by its id; a new project named by hand does not take the prefix.
		if _, found, err := p.Cluster.Repository(ctx, project); err != nil {
			return nil, err
		} else if !found {
			return nil, &domain.ReservedProjectNameError{Name: req.Name}
		}
	}
	if req.Repository != "" {
		if _, err := domain.ParseRepository(req.Repository); err != nil {
			return nil, err
		}
	}
	exists, marked, err := p.Cluster.Namespace(ctx, project)
	if err != nil {
		return nil, err
	}
	if exists && !marked {
		return nil, &ForeignNamespaceError{Namespace: req.Name}
	}
	model, err := modelValues(req.APIKey, req.OAuthToken)
	if err != nil {
		return nil, err
	}
	repository, err := p.repository(ctx, project, req.Repository)
	if err != nil {
		return nil, err
	}
	return p.steps(ctx, project, repository, model), nil
}

// steps runs the steps of the preparation in order and stops at the first one that fails.
func (p *Preparer) steps(ctx context.Context, project domain.ProjectID, repository domain.RepositoryName, model map[string]string) *domain.Preparation {
	prep := domain.NewPreparation(project)
	for step, ok := prep.Next(); ok; step, ok = prep.Next() {
		if err := p.do(ctx, project, step, repository, model); err != nil {
			prep.Fail(step, stepCause(err, repository.String(), ForgeUser(project)))
			p.logFailure(project, step, repository.String(), err)
			break
		}
		prep.Done(step)
	}
	return prep
}

// repository returns the repository of the project: the recorded one, or else the requested one (Owner/<project> when the
// request names none), recorded before any step. A request that names another repository than the recorded one is a
// *RepositoryConflictError.
func (p *Preparer) repository(ctx context.Context, project domain.ProjectID, requested string) (domain.RepositoryName, error) {
	recorded, found, err := p.Cluster.Repository(ctx, project)
	if err != nil {
		return domain.RepositoryName{}, err
	}
	if !found {
		wanted := requested
		if wanted == "" {
			wanted = p.Owner + "/" + string(project)
		}
		if _, err := domain.ParseRepository(wanted); err != nil {
			return domain.RepositoryName{}, err
		}
		if recorded, err = p.Cluster.RecordRepository(ctx, project, wanted); err != nil {
			return domain.RepositoryName{}, err
		}
	}
	if requested != "" && recorded != requested {
		return domain.RepositoryName{}, &RepositoryConflictError{Project: string(project), Recorded: recorded, Requested: requested}
	}
	return domain.ParseRepository(recorded)
}

func (p *Preparer) do(ctx context.Context, project domain.ProjectID, step domain.ProjectStep, repository domain.RepositoryName, model map[string]string) error {
	user := ForgeUser(project)
	switch step {
	case domain.StepForgeAccount:
		if err := p.Forge.EnsureAccount(ctx, user); err != nil {
			return err
		}
		if repository.External() {
			return nil
		}
		if err := p.Forge.AddCollaborator(ctx, repository.String(), user); err != nil {
			return err
		}
		return p.EnsureGate(ctx, project, repository)
	case domain.StepCredentials:
		missing, err := p.Cluster.Missing(ctx, project)
		if err != nil {
			return err
		}
		values, source := map[string]string{}, ""
		for k, v := range model {
			values[k] = v
		}
		if len(model) > 0 {
			source = ModelSourceProject
		} else if slices.Contains(RequiredMissing(missing), ModelKeys[0]) {
			key, found, err := p.clusterKey(ctx)
			if err != nil {
				return err
			}
			if !found {
				return &ModelKeyMissingError{}
			}
			values, source = clusterModelValues(key.Value), ModelSourceCluster
		}
		// ponytail: a Secret that holds a token keeps it; rotation (task 3.6) issues a new one on request.
		if slices.Contains(missing, "forge-user") || slices.Contains(missing, "forge-token") {
			token, err := p.Forge.IssueToken(ctx, user)
			if err != nil {
				return err
			}
			values["forge-user"], values["forge-token"] = user, token
		}
		if len(values) == 0 {
			return nil
		}
		return p.Cluster.WriteCredentials(ctx, project, values, source)
	default:
		return p.Cluster.Ensure(ctx, project, step)
	}
}

// clusterKey reads the key of the model of the cluster; found is false without one.
func (p *Preparer) clusterKey(ctx context.Context) (ClusterModelKey, bool, error) {
	if p.ClusterKey == nil {
		return ClusterModelKey{}, false, nil
	}
	return p.ClusterKey.Get(ctx)
}

// stepCause is the cause of a failed step, as nexusadm shows it. A refusal of the forge names the call, the status and what
// to do; any other error gives its own message.
func stepCause(err error, repository, user string) string {
	var refused *ForgeStatusError
	if !errors.As(err, &refused) {
		return err.Error()
	}
	switch {
	case refused.Call == ForgeCallCollaborator && refused.Status == http.StatusNotFound:
		return fmt.Sprintf("The forge answered 404 when the operator added %s as a collaborator of %s: the repository does not "+
			"exist on the forge. Create it, or name an existing repository with --repository, then run the preparation again.",
			user, repository)
	case refused.Status == http.StatusUnauthorized || refused.Status == http.StatusForbidden:
		return fmt.Sprintf("The forge answered %d to the %s call of the operator: its admin token is revoked or lacks a scope "+
			"(write:admin, write:repository, read:user). Check the token of the Secret nexus-operator-forge, then run the "+
			"preparation again.", refused.Status, refused.Call)
	default:
		return fmt.Sprintf("The forge answered %d to the %s call of the operator. Check the logs of the Forgejo pod, then run "+
			"the preparation again.", refused.Status, refused.Call)
	}
}

// logFailure logs a failed step once, at warning level: the cause is also in the answer to the caller.
func (p *Preparer) logFailure(project domain.ProjectID, step domain.ProjectStep, repository string, err error) {
	if p.Log == nil {
		return
	}
	attrs := []any{"project", project, "step", step, "repository", repository, "cause", err}
	var refused *ForgeStatusError
	if errors.As(err, &refused) {
		attrs = append(attrs, "forge_call", refused.Call, "forge_status", refused.Status)
	}
	p.Log.Warn("a step of the preparation of a project failed", attrs...)
}

// RotateCredentials asks for new credentials of a prepared project: always a new token of the forge, and the key of the
// model when APIKey is set.
type RotateCredentials struct {
	Name       string
	APIKey     string
	OAuthToken string // in place of APIKey; never both
}

// modelValues are the values of the Secret for the credential of the model a request gives: the one given, and the other
// removed (an empty value removes a key), so that a former key never shadows the token. None given: no value.
func modelValues(apiKey, oauthToken string) (map[string]string, error) {
	switch {
	case apiKey != "" && oauthToken != "":
		return nil, &ModelCredentialsConflictError{}
	case apiKey != "":
		return map[string]string{ModelKeys[0]: apiKey, ModelKeys[1]: ""}, nil
	case oauthToken != "":
		return map[string]string{ModelKeys[0]: "", ModelKeys[1]: oauthToken}, nil
	}
	return map[string]string{}, nil
}

// Rotate issues a new token of the forge account of the project and writes it into the Secret, with the key of the model
// when the request gives one. The forge drops the former token of the account (Forge.IssueToken). A run in progress keeps
// the values its pod mounted at its start. A project the operator did not prepare is an *UnknownProjectError.
func (p *Preparer) Rotate(ctx context.Context, req RotateCredentials) error {
	project, err := domain.NewProjectName(req.Name)
	if err != nil {
		return err
	}
	exists, marked, err := p.Cluster.Namespace(ctx, project)
	if err != nil {
		return err
	}
	if !exists || !marked {
		return &UnknownProjectError{Project: project}
	}
	model, err := modelValues(req.APIKey, req.OAuthToken)
	if err != nil {
		return err
	}
	user := ForgeUser(project)
	token, err := p.Forge.IssueToken(ctx, user)
	if err != nil {
		return err
	}
	values, source := map[string]string{"forge-user": user, "forge-token": token}, ""
	for k, v := range model {
		values[k] = v
	}
	if len(model) > 0 {
		source = ModelSourceProject
	}
	return p.Cluster.WriteCredentials(ctx, project, values, source)
}
