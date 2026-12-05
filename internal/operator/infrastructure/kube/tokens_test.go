package kube_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	corev1 "k8s.io/api/core/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	"github.com/gplanchat/susan/internal/operator/application"
	"github.com/gplanchat/susan/internal/operator/infrastructure/kube"
)

var _ kube.TokenIssuer = (*kube.TokenSecrets)(nil)

func tokenSecretsOn(funcs interceptor.Funcs) (*kube.TokenSecrets, *application.RunTokens, client.Client) {
	tokens, _ := application.NewRunTokens([]byte(strings.Repeat("k", 32)))
	c := fake.NewClientBuilder().WithInterceptorFuncs(funcs).Build()
	return kube.NewTokenSecrets(c, c, tokens), tokens, c
}

func TestIssueStoresTheTokenOfTheRunInASecretOfItsProject(t *testing.T) {
	issuer, tokens, c := tokenSecretsOn(interceptor.Funcs{})

	mustDo(t, issuer.Issue(context.Background(), "proj-a", "run-1"))
	mustDo(t, issuer.Issue(context.Background(), "proj-a", "run-1"))

	var secret corev1.Secret
	mustDo(t, c.Get(context.Background(), client.ObjectKey{Namespace: "proj-a", Name: kube.TokenSecretName("run-1")}, &secret))
	if string(secret.Data["token"]) != tokens.Token("run-1") || secret.Labels[kube.InputsLabel] != "" || secret.Labels["nexus.dashboard/token"] != "true" {
		t.Errorf("got labels %v", secret.Labels)
	}
}

func TestRevokeDeletesTheTokenAndSucceedsWhenItIsGone(t *testing.T) {
	issuer, _, c := tokenSecretsOn(interceptor.Funcs{})
	mustDo(t, issuer.Issue(context.Background(), "proj-a", "run-1"))

	mustDo(t, issuer.Revoke(context.Background(), "proj-a", "run-1"))
	mustDo(t, issuer.Revoke(context.Background(), "proj-a", "run-1"))

	var secret corev1.Secret
	if err := c.Get(context.Background(), client.ObjectKey{Namespace: "proj-a", Name: kube.TokenSecretName("run-1")}, &secret); err == nil {
		t.Error("the token Secret is still there")
	}
}

func TestAClusterThatCannotAnswerGivesTheCauseOnIssueAndRevoke(t *testing.T) {
	down := errors.New("connection refused")
	issuer, _, _ := tokenSecretsOn(interceptor.Funcs{
		Get: func(context.Context, client.WithWatch, client.ObjectKey, client.Object, ...client.GetOption) error {
			return down
		},
		Delete: func(context.Context, client.WithWatch, client.Object, ...client.DeleteOption) error { return down },
	})

	issueErr := issuer.Issue(context.Background(), "proj-a", "run-1")
	revokeErr := issuer.Revoke(context.Background(), "proj-a", "run-1")

	for op, err := range map[string]error{"issue": issueErr, "revoke": revokeErr} {
		var failed *kube.TokenError
		if !errors.As(err, &failed) || failed.Op != op || !errors.Is(err, down) {
			t.Errorf("%s: got %v", op, err)
		}
	}
}
