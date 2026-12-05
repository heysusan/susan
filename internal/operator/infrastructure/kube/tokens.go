package kube

import (
	"context"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"

	"github.com/gplanchat/susan/internal/operator/application"
	"github.com/gplanchat/susan/internal/operator/domain"
)

// TokenLabel marks the Secrets that hold the token of a run.
const TokenLabel = "nexus.dashboard/token"

// TokenError wraps a failure of the cluster while a token is stored or removed; Op is issue or revoke.
type TokenError struct {
	Op  string
	Err error
}

func (*TokenError) Error() string {
	return "The operator could not store or remove the token of a run in the cluster."
}
func (e *TokenError) Unwrap() error { return e.Err }

// TokenSecrets is the TokenIssuer that stores the token of a run in a Secret of its project, from where the pod reads it.
type TokenSecrets struct {
	r      client.Reader
	c      client.Client
	tokens *application.RunTokens
}

func NewTokenSecrets(r client.Reader, c client.Client, tokens *application.RunTokens) *TokenSecrets {
	return &TokenSecrets{r: r, c: c, tokens: tokens}
}

func (s *TokenSecrets) Issue(ctx context.Context, project domain.ProjectID, run domain.RunID) error {
	secret := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Namespace: string(project), Name: TokenSecretName(run)}}
	_, err := controllerutil.CreateOrUpdate(ctx, s.c, secret, func() error {
		secret.Type = corev1.SecretTypeOpaque
		secret.Labels = map[string]string{TokenLabel: "true"}
		secret.Data = map[string][]byte{"token": []byte(s.tokens.Token(run))}
		return nil
	})
	if err != nil {
		return &TokenError{Op: "issue", Err: err}
	}
	return nil
}

func (s *TokenSecrets) Revoke(ctx context.Context, project domain.ProjectID, run domain.RunID) error {
	err := s.c.Delete(ctx, &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Namespace: string(project), Name: TokenSecretName(run)}})
	if err != nil && !apierrors.IsNotFound(err) {
		return &TokenError{Op: "revoke", Err: err}
	}
	return nil
}
