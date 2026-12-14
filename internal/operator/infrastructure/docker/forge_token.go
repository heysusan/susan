package docker

import (
	"context"
	"errors"
	"io/fs"

	"github.com/gplanchat/susan/internal/operator/application"
	"github.com/gplanchat/susan/internal/operator/domain"
)

var _ application.ForgeTokens = CredentialFiles{}

// Token reads Dir/<project>/forge-token, trailing new line removed. An absent or blank file gives
// application.ForgeTokenMissingError.
func (c CredentialFiles) Token(_ context.Context, project domain.ProjectID) (string, error) {
	token, err := c.read(project, "forge-token")
	if errors.Is(err, fs.ErrNotExist) {
		return "", &application.ForgeTokenMissingError{Project: project, Err: err}
	}
	if err != nil {
		return "", err
	}
	if token == "" {
		return "", &application.ForgeTokenMissingError{Project: project}
	}
	return token, nil
}
