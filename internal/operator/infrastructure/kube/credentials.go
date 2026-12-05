package kube

import (
	"context"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/gplanchat/susan/internal/operator/application"
	"github.com/gplanchat/susan/internal/operator/domain"
)

// CredentialsSecret is the Secret of a project that holds the key of the model and the forge account of its runs.
const CredentialsSecret = application.CredentialsSecret

// CredentialKeys are the keys of CredentialsSecret, and the only ones.
var CredentialKeys = application.CredentialKeys

// SecretCredentials reads the credentials Secret of a project from the API server, a stale cache would refuse a project
// that just received its Secret. It looks at which keys hold a value and reads no value out.
type SecretCredentials struct{ r client.Reader }

func NewSecretCredentials(r client.Reader) *SecretCredentials { return &SecretCredentials{r: r} }

func (c *SecretCredentials) Missing(ctx context.Context, project domain.ProjectID) ([]string, error) {
	var secret corev1.Secret
	err := c.r.Get(ctx, client.ObjectKey{Namespace: string(project), Name: CredentialsSecret}, &secret)
	if apierrors.IsNotFound(err) {
		return append([]string(nil), CredentialKeys...), nil
	}
	if err != nil {
		return nil, err
	}
	var missing []string
	for _, key := range CredentialKeys {
		if len(secret.Data[key]) == 0 {
			missing = append(missing, key)
		}
	}
	return missing, nil
}
