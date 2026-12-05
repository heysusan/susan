package docker_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/gplanchat/susan/internal/operator/application"
	"github.com/gplanchat/susan/internal/operator/infrastructure/docker"
)

func credentialFiles(t *testing.T, project string, values map[string]string) docker.CredentialFiles {
	t.Helper()
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, project), 0o700); err != nil {
		t.Fatal(err)
	}
	for key, value := range values {
		if err := os.WriteFile(filepath.Join(dir, project, key), []byte(value), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return docker.CredentialFiles{Dir: dir}
}

// The files of a project hold the keys of the Secret of the cluster, one value per file; an empty file counts as missing.
func TestTheCredentialFilesNameTheMissingKeysAndReadTheValues(t *testing.T) {
	files := credentialFiles(t, "susan", map[string]string{"anthropic-api-key": "sk-1\n", "forge-user": "bot", "forge-token": " \n"})
	var _ application.Credentials = files
	var _ application.CredentialsDirectory = files

	missing, err := files.Missing(context.Background(), "susan")
	if err != nil || !slices.Equal(missing, []string{"claude-code-oauth-token", "forge-token"}) {
		t.Fatalf("Missing = %v, %v", missing, err)
	}
	if missing, _ := files.Missing(context.Background(), "other"); !slices.Equal(missing, application.CredentialKeys) {
		t.Errorf("Missing for a project without a folder = %v", missing)
	}
	if dir := files.Directory("susan"); dir != filepath.Join(files.Dir, "susan") {
		t.Errorf("Directory = %q", dir)
	}
	values, err := files.Read("susan", "anthropic-api-key", "forge-user")
	if err != nil || values["anthropic-api-key"] != "sk-1" || values["forge-user"] != "bot" {
		t.Fatalf("Read = %v, %v", values, err)
	}
}

// A project name never leads outside the folder of the credentials.
func TestAProjectNameOutsideTheFolderIsRefused(t *testing.T) {
	files := credentialFiles(t, "susan", nil)
	var unsafe *docker.UnsafeProjectError
	if _, err := files.Missing(context.Background(), "../susan"); !errors.As(err, &unsafe) || unsafe.Project != "../susan" {
		t.Fatalf("Missing(../susan) = %v", err)
	}
	if _, err := files.Read("../susan", "forge-user"); !errors.As(err, &unsafe) {
		t.Fatalf("Read(../susan) = %v", err)
	}
}
