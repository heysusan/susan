package docker_test

import (
	"context"
	"errors"
	"testing"

	"github.com/gplanchat/susan/internal/operator/application"
)

// The docker engine reads the forge token of a project in Dir/<project>/forge-token, for the merge by the operator.
func TestForgeTokenFile(t *testing.T) {
	t.Run("the file gives its content without the new line", func(t *testing.T) {
		files := credentialFiles(t, "proj-a", map[string]string{"forge-token": "tok-1\n"})
		var _ application.ForgeTokens = files

		token, err := files.Token(context.Background(), "proj-a")
		if err != nil || token != "tok-1" {
			t.Fatalf("Token = %q, %v", token, err)
		}
	})

	t.Run("an absent file gives ForgeTokenMissingError", func(t *testing.T) {
		files := credentialFiles(t, "proj-a", map[string]string{"forge-user": "bot"})

		_, err := files.Token(context.Background(), "proj-a")
		var missing *application.ForgeTokenMissingError
		if !errors.As(err, &missing) || missing.Project != "proj-a" {
			t.Fatalf("Token without the file = %v, want ForgeTokenMissingError for proj-a", err)
		}
	})
}
