package controlplane

import (
	"context"

	"github.com/gplanchat/susan/internal/operator/application"
	"github.com/gplanchat/susan/internal/operator/domain"
)

// InvalidTokenError reports a token that does not belong to the run. The token is never in it.
type InvalidTokenError struct{ Run domain.RunID }

func (*InvalidTokenError) Error() string { return "The token does not belong to this run." }

// TokenAuth accepts the token made for the run. The pod identity (the peer certificate) joins it with the security change.
type TokenAuth struct{ tokens *application.RunTokens }

func NewTokenAuth(tokens *application.RunTokens) *TokenAuth { return &TokenAuth{tokens: tokens} }

func (a *TokenAuth) Authenticate(_ context.Context, run domain.RunID, token string) error {
	if !a.tokens.Valid(run, token) {
		return &InvalidTokenError{Run: run}
	}
	return nil
}
