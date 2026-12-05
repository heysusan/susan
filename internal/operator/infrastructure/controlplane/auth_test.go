package controlplane_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/gplanchat/susan/internal/operator/application"
	"github.com/gplanchat/susan/internal/operator/infrastructure/controlplane"
)

func TestTheTokenAuthenticatorAcceptsTheTokenOfTheRunAndRefusesTheOthers(t *testing.T) {
	tokens, _ := application.NewRunTokens([]byte(strings.Repeat("k", 32)))
	auth := controlplane.NewTokenAuth(tokens)

	if err := auth.Authenticate(context.Background(), "run-1", tokens.Token("run-1")); err != nil {
		t.Fatal(err)
	}
	err := auth.Authenticate(context.Background(), "run-1", tokens.Token("run-2"))

	var refused *controlplane.InvalidTokenError
	if !errors.As(err, &refused) || refused.Run != "run-1" || strings.Contains(err.Error(), tokens.Token("run-2")) {
		t.Errorf("got %v", err)
	}
}
