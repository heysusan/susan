package kube_test

import (
	"context"
	"errors"
	"testing"

	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	"github.com/gplanchat/susan/internal/operator/application"
	"github.com/gplanchat/susan/internal/operator/infrastructure/kube"
)

// The kube engine reads the forge token of a project in the key forge-token of its credentials Secret, for the merge
// by the operator.
func TestForgeTokenSecret(t *testing.T) {
	t.Run("the key of the Secret of the project is returned", func(t *testing.T) {
		c := fake.NewClientBuilder().WithObjects(credentialsSecret(map[string]string{"forge-user": "bot", "forge-token": "tok-1"})).Build()

		token, err := kube.NewSecretCredentials(c).Token(context.Background(), "proj-a")
		if err != nil || token != "tok-1" {
			t.Fatalf("Token = %q, %v", token, err)
		}
	})

	t.Run("a Secret without the key gives ForgeTokenMissingError", func(t *testing.T) {
		c := fake.NewClientBuilder().WithObjects(credentialsSecret(map[string]string{"forge-user": "bot"})).Build()

		_, err := kube.NewSecretCredentials(c).Token(context.Background(), "proj-a")
		var missing *application.ForgeTokenMissingError
		if !errors.As(err, &missing) || missing.Project != "proj-a" {
			t.Fatalf("Token without the key = %v, want ForgeTokenMissingError for proj-a", err)
		}
	})
}
