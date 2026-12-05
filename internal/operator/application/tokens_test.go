package application_test

import (
	"errors"
	"strings"
	"testing"

	"github.com/gplanchat/susan/internal/operator/application"
)

var tokenKey = []byte(strings.Repeat("k", 32))

func TestATokenIsValidForTheRunItWasMadeFor(t *testing.T) {
	tokens, err := application.NewRunTokens(tokenKey)
	if err != nil {
		t.Fatal(err)
	}

	token := tokens.Token("run-1")

	if token == "" || !tokens.Valid("run-1", token) {
		t.Errorf("the token %q is not valid for its run", token)
	}
	if tokens.Token("run-1") != token {
		t.Error("the token of a run changes between two calls")
	}
}

func TestATokenIsNotValidForAnotherRunNorWhenChanged(t *testing.T) {
	tokens, _ := application.NewRunTokens(tokenKey)
	token := tokens.Token("run-1")

	for name, presented := range map[string]string{"another run": tokens.Token("run-2"), "empty": "", "truncated": token[:len(token)-1], "extended": token + "0"} {
		if tokens.Valid("run-1", presented) {
			t.Errorf("%s: the token is accepted", name)
		}
	}
}

func TestATokenMadeWithAnotherKeyIsNotValid(t *testing.T) {
	a, _ := application.NewRunTokens(tokenKey)
	b, _ := application.NewRunTokens([]byte(strings.Repeat("z", 32)))

	if b.Valid("run-1", a.Token("run-1")) {
		t.Error("a token of another key is accepted")
	}
}

func TestAKeyThatIsTooShortIsRefusedWithoutItsValue(t *testing.T) {
	_, err := application.NewRunTokens([]byte("short"))

	var invalid *application.InvalidTokenKeyError
	if !errors.As(err, &invalid) || strings.Contains(err.Error(), "short") {
		t.Errorf("got %v", err)
	}
}

func TestTheIdentityOfTheOperatorIsBoundToTheRunAndIsNotTheTokenOfTheRun(t *testing.T) {
	tokens, _ := application.NewRunTokens(tokenKey)
	identity := tokens.OperatorToken("run-1")

	if !tokens.ValidOperator("run-1", identity) || tokens.ValidOperator("run-2", identity) {
		t.Error("the identity of the operator is not bound to its run")
	}
	if tokens.Valid("run-1", identity) || tokens.ValidOperator("run-1", tokens.Token("run-1")) {
		t.Error("the token of a run and the identity of the operator open the same door")
	}
}
