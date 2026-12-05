package docker

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/gplanchat/susan/internal/operator/application"
	"github.com/gplanchat/susan/internal/operator/domain"
)

// CredentialFiles keeps the credentials of each project in files, Dir/<project>/<key>, with the keys of the Secret of the
// cluster (application.CredentialKeys), one value per file. A file that holds only blanks counts as missing.
type CredentialFiles struct{ Dir string }

var (
	_ application.Credentials          = CredentialFiles{}
	_ application.CredentialsDirectory = CredentialFiles{}
)

// UnsafeProjectError tells that a project name would lead outside the folder of the credentials.
type UnsafeProjectError struct{ Project domain.ProjectID }

func (*UnsafeProjectError) Error() string {
	return "the name of the project cannot name a folder of credentials"
}

// CredentialReadError tells that a file of credentials exists but cannot be read; the cause says why.
type CredentialReadError struct {
	Project domain.ProjectID
	Key     string
	Err     error
}

func (*CredentialReadError) Error() string {
	return "a file of credentials of the project cannot be read"
}
func (e *CredentialReadError) Unwrap() error { return e.Err }

func (c CredentialFiles) Directory(project domain.ProjectID) string {
	return filepath.Join(c.Dir, string(project))
}

func (c CredentialFiles) Missing(_ context.Context, project domain.ProjectID) ([]string, error) {
	var missing []string
	for _, key := range application.CredentialKeys {
		value, err := c.read(project, key)
		var unsafe *UnsafeProjectError
		switch {
		case errors.As(err, &unsafe):
			return nil, err
		case errors.Is(err, fs.ErrNotExist):
			missing = append(missing, key)
		case err != nil:
			return nil, err
		case value == "":
			missing = append(missing, key)
		}
	}
	return missing, nil
}

// Read returns the values of keys for project. A missing file is an error: Missing is asked first.
func (c CredentialFiles) Read(project domain.ProjectID, keys ...string) (map[string]string, error) {
	values := make(map[string]string, len(keys))
	for _, key := range keys {
		value, err := c.read(project, key)
		if err != nil {
			return nil, err
		}
		values[key] = value
	}
	return values, nil
}

func (c CredentialFiles) read(project domain.ProjectID, key string) (string, error) {
	if !filepath.IsLocal(string(project)) || strings.ContainsRune(string(project), filepath.Separator) {
		return "", &UnsafeProjectError{Project: project}
	}
	raw, err := os.ReadFile(filepath.Join(c.Dir, string(project), key))
	if err != nil {
		return "", &CredentialReadError{Project: project, Key: key, Err: err}
	}
	return strings.TrimSpace(string(raw)), nil
}
