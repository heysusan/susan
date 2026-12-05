package kube

import (
	"context"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/gplanchat/susan/internal/operator/application"
	"github.com/gplanchat/susan/internal/operator/domain"
)

// ModelCredentialSecret is the Secret of the namespace of the operator that keeps the credential of the model of the
// cluster, under the key of its kind (anthropic-api-key or claude-code-oauth-token), with the date it was set (updated-at).
// The chart creates it with every key empty; an empty key is not set.
const ModelCredentialSecret = "nexus-model-credential"

// ModelSourceAnnotation records, on the credentials Secret of a project, where its credential of the model comes from:
// application.ModelSourceCluster or application.ModelSourceProject.
const ModelSourceAnnotation = "nexus.dashboard/model-credential"

const updatedAtKey = "updated-at"

// ClusterModelCredential keeps the credential of the model of the cluster in ModelCredentialSecret. Every read goes through
// the reader, which must read from the API server (the manager's GetAPIReader); the writer only updates. It only gets and
// updates that Secret: the Role of the chart grants nothing else.
type ClusterModelCredential struct {
	r         client.Reader
	w         client.Writer
	namespace string
}

func NewClusterModelCredential(r client.Reader, w client.Writer, namespace string) *ClusterModelCredential {
	return &ClusterModelCredential{r: r, w: w, namespace: namespace}
}

// Get returns the credential of the model of the cluster; found is false when the Secret is absent or holds no value.
func (m *ClusterModelCredential) Get(ctx context.Context) (application.ClusterModelKey, bool, error) {
	var secret corev1.Secret
	err := m.r.Get(ctx, client.ObjectKey{Namespace: m.namespace, Name: ModelCredentialSecret}, &secret)
	if apierrors.IsNotFound(err) {
		return application.ClusterModelKey{}, false, nil
	}
	if err != nil {
		return application.ClusterModelKey{}, false, wrap("model-credential", err)
	}
	for _, k := range application.ModelKeys {
		if value := string(secret.Data[k]); value != "" {
			// A date that does not parse is left at zero: the value stays usable.
			at, _ := time.Parse(time.RFC3339, string(secret.Data[updatedAtKey]))
			return application.ClusterModelKey{Value: value, UpdatedAt: at}, true, nil
		}
	}
	return application.ClusterModelKey{}, false, nil
}

// Put replaces the credential of the model of the cluster: the value under the key of its kind, the other key emptied, and
// the date. A missing Secret is an *application.ModelCredentialStoreMissingError.
func (m *ClusterModelCredential) Put(ctx context.Context, key application.ClusterModelKey) error {
	var secret corev1.Secret
	err := m.r.Get(ctx, client.ObjectKey{Namespace: m.namespace, Name: ModelCredentialSecret}, &secret)
	if apierrors.IsNotFound(err) {
		return &application.ModelCredentialStoreMissingError{Namespace: m.namespace, Secret: ModelCredentialSecret, Err: err}
	}
	if err != nil {
		return wrap("model-credential", err)
	}
	if secret.Data == nil {
		secret.Data = map[string][]byte{}
	}
	for _, k := range application.ModelKeys {
		secret.Data[k] = []byte{}
	}
	secret.Data[application.ModelKeyOf(key.Value)] = []byte(key.Value)
	secret.Data[updatedAtKey] = []byte(key.UpdatedAt.UTC().Format(time.RFC3339))
	if err := m.w.Update(ctx, &secret); err != nil {
		return wrap("model-credential", err)
	}
	return nil
}

// ProjectModels reads and writes the credential of the model in the credentials Secret of a project. Every read goes through
// the reader, which must read from the API server (the manager's GetAPIReader); the writer only writes.
type ProjectModels struct {
	r client.Reader
	w client.Writer
}

func NewProjectModels(r client.Reader, w client.Writer) *ProjectModels {
	return &ProjectModels{r: r, w: w}
}

// ModelCredential returns the credential of the model of the project and its source; all empty without Secret.
func (p *ProjectModels) ModelCredential(ctx context.Context, project domain.ProjectID) (application.ProjectModelState, error) {
	var secret corev1.Secret
	err := p.r.Get(ctx, client.ObjectKey{Namespace: string(project), Name: CredentialsSecret}, &secret)
	if apierrors.IsNotFound(err) {
		return application.ProjectModelState{}, nil
	}
	if err != nil {
		return application.ProjectModelState{}, wrap("credentials", err)
	}
	state := application.ProjectModelState{Source: secret.Annotations[ModelSourceAnnotation]}
	for _, k := range application.ModelKeys {
		if value := string(secret.Data[k]); value != "" {
			state.Key, state.Value = k, value
			break
		}
	}
	return state, nil
}

// WriteCredentials merges values into the credentials Secret of the project, which it creates when missing. It keeps the
// keys it is not given, removes those given an empty value, records source in ModelSourceAnnotation when it is not empty,
// and writes no value anywhere else.
func (p *ProjectModels) WriteCredentials(ctx context.Context, project domain.ProjectID, values map[string]string, source string) error {
	var secret corev1.Secret
	err := p.r.Get(ctx, client.ObjectKey{Namespace: string(project), Name: CredentialsSecret}, &secret)
	found := err == nil
	if err != nil && !apierrors.IsNotFound(err) {
		return wrap("credentials", err)
	}
	if !found {
		secret = corev1.Secret{ObjectMeta: metav1.ObjectMeta{Namespace: string(project), Name: CredentialsSecret}}
	}
	if secret.Data == nil {
		secret.Data = map[string][]byte{}
	}
	for k, v := range values {
		if v == "" {
			delete(secret.Data, k)
			continue
		}
		secret.Data[k] = []byte(v)
	}
	if source != "" {
		if secret.Annotations == nil {
			secret.Annotations = map[string]string{}
		}
		secret.Annotations[ModelSourceAnnotation] = source
	}
	secret.Type = corev1.SecretTypeOpaque
	if found {
		err = p.w.Update(ctx, &secret)
	} else {
		err = p.w.Create(ctx, &secret)
	}
	if err != nil {
		return wrap("credentials", err)
	}
	return nil
}
