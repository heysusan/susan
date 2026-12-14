package kube

import (
	"context"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/gplanchat/susan/internal/operator/application"
	"github.com/gplanchat/susan/internal/operator/domain"
)

var _ application.ForgeTokens = (*SecretCredentials)(nil)

// Token reads the key forge-token of CredentialsSecret in the namespace of the project. An absent Secret or an empty key
// gives application.ForgeTokenMissingError.
func (c *SecretCredentials) Token(ctx context.Context, project domain.ProjectID) (string, error) {
	var secret corev1.Secret
	err := c.r.Get(ctx, client.ObjectKey{Namespace: string(project), Name: CredentialsSecret}, &secret)
	if apierrors.IsNotFound(err) {
		return "", &application.ForgeTokenMissingError{Project: project, Err: err}
	}
	if err != nil {
		return "", err
	}
	token := string(secret.Data["forge-token"])
	if token == "" {
		return "", &application.ForgeTokenMissingError{Project: project}
	}
	return token, nil
}
