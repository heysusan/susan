package application

import (
	"context"
	"strings"
	"time"

	"github.com/gplanchat/susan/internal/operator/domain"
)

// The source of the credential of the model of a project, as its credentials Secret records it.
const (
	// ModelSourceCluster: the project holds a copy of the key of the cluster, which a new key of the cluster replaces.
	ModelSourceCluster = "cluster"
	// ModelSourceProject: the project holds a key of its own, given explicitly; the key of the cluster never replaces it.
	ModelSourceProject = "project"
)

// oauthPrefix starts every OAuth token of Claude Code (claude setup-token).
const oauthPrefix = "sk-ant-oat01-"

// ModelKeyOf is the key of the credentials Secret that a credential of the model goes under: claude-code-oauth-token for an
// OAuth token of Claude Code, anthropic-api-key for any other value.
func ModelKeyOf(value string) string {
	if strings.HasPrefix(value, oauthPrefix) {
		return ModelKeys[1]
	}
	return ModelKeys[0]
}

// ClusterModelKey is the credential of the model of the cluster, shared by the projects without a key of their own.
type ClusterModelKey struct {
	Value     string
	UpdatedAt time.Time
}

// ClusterModelCredential keeps the credential of the model of the cluster. Get returns found false when none is set.
type ClusterModelCredential interface {
	Get(ctx context.Context) (ClusterModelKey, bool, error)
	Put(ctx context.Context, key ClusterModelKey) error
}

// ProjectModelState is the credential of the model a project holds: the key of the Secret that holds it, its value (both
// empty when the project holds none) and its source, empty when the Secret records none.
type ProjectModelState struct {
	Key, Value, Source string
}

// ProjectModels reads and writes the credential of the model in the credentials Secret of a project. WriteCredentials
// merges the values as ProjectCluster.WriteCredentials does, and records source when it is not empty.
type ProjectModels interface {
	ModelCredential(ctx context.Context, project domain.ProjectID) (ProjectModelState, error)
	WriteCredentials(ctx context.Context, project domain.ProjectID, values map[string]string, source string) error
}

// clusterModelValues are the values of the credentials Secret for the key of the cluster: the value under the key its kind
// names, and the other key removed.
func clusterModelValues(value string) map[string]string {
	values := map[string]string{ModelKeys[0]: "", ModelKeys[1]: ""}
	values[ModelKeyOf(value)] = value
	return values
}

// ModelCredentialStatus is what may be read of the credential of the model of the cluster: whether it is set, its kind (the
// key of the credentials Secret it goes under) and when it was set. Never the value.
type ModelCredentialStatus struct {
	Set       bool
	Kind      string
	UpdatedAt time.Time
}

// ModelCredentialAdmin sets and describes the credential of the model of the cluster.
type ModelCredentialAdmin struct {
	Store ClusterModelCredential
	Clock func() time.Time
}

// Set replaces the credential of the model of the cluster. The value is trimmed; an empty value, or one that holds a blank
// character, is a *ModelCredentialInvalidError and nothing is stored. Each project that uses the key of the cluster receives
// the new one at its next run.
func (a *ModelCredentialAdmin) Set(ctx context.Context, value string) (ModelCredentialStatus, error) {
	value = strings.TrimSpace(value)
	if value == "" || strings.ContainsFunc(value, func(r rune) bool { return r <= ' ' }) {
		return ModelCredentialStatus{}, &ModelCredentialInvalidError{}
	}
	key := ClusterModelKey{Value: value, UpdatedAt: a.Clock().UTC()}
	if err := a.Store.Put(ctx, key); err != nil {
		return ModelCredentialStatus{}, err
	}
	return statusOf(key), nil
}

// Status describes the credential of the model of the cluster.
func (a *ModelCredentialAdmin) Status(ctx context.Context) (ModelCredentialStatus, error) {
	key, found, err := a.Store.Get(ctx)
	if err != nil || !found {
		return ModelCredentialStatus{}, err
	}
	return statusOf(key), nil
}

func statusOf(key ClusterModelKey) ModelCredentialStatus {
	return ModelCredentialStatus{Set: true, Kind: ModelKeyOf(key.Value), UpdatedAt: key.UpdatedAt}
}

// syncModelCredential gives a project the current key of the cluster before a run reads its credentials: when the project
// uses the key of the cluster, or holds no credential of the model at all, and its copy differs. A project with a key of
// its own keeps it. Without the two ports (docker engine), or without a key of the cluster, nothing is done.
func (o *Operator) syncModelCredential(ctx context.Context, project domain.ProjectID) error {
	if o.d.ClusterKey == nil || o.d.ProjectModels == nil {
		return nil
	}
	state, err := o.d.ProjectModels.ModelCredential(ctx, project)
	if err != nil {
		return dep("model-credential", "read project", err)
	}
	if state.Value != "" && state.Source != ModelSourceCluster {
		return nil
	}
	key, found, err := o.d.ClusterKey.Get(ctx)
	if err != nil {
		return dep("model-credential", "read cluster", err)
	}
	if !found || (state.Value == key.Value && state.Key == ModelKeyOf(key.Value)) {
		return nil
	}
	if err := o.d.ProjectModels.WriteCredentials(ctx, project, clusterModelValues(key.Value), ModelSourceCluster); err != nil {
		return dep("model-credential", "write project", err)
	}
	o.log.Info("the key of the cluster was copied to the project", "project", project, "kind", ModelKeyOf(key.Value))
	return nil
}
