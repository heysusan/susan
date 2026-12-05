package application

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"

	"github.com/gplanchat/susan/internal/operator/domain"
)

// minTokenKey is the shortest key accepted: the size of the SHA-256 output.
const minTokenKey = 32

// RunTokens makes the token an agent presents in its Hello. A token is the HMAC of the run identifier under a key only
// the operator holds: it needs no storage, survives a restart of the operator, and is valid for one run. It lives as long
// as the run does, since the operator ignores the messages of a finished run.
// ponytail: no expiry and no rotation, the security change replaces this with short-lived tokens bound to the pod identity.
type RunTokens struct{ key []byte }

func NewRunTokens(key []byte) (*RunTokens, error) {
	if len(key) < minTokenKey {
		return nil, &InvalidTokenKeyError{}
	}
	return &RunTokens{key: append([]byte(nil), key...)}, nil
}

func (t *RunTokens) Token(run domain.RunID) string {
	mac := hmac.New(sha256.New, t.key)
	mac.Write([]byte(run))
	return hex.EncodeToString(mac.Sum(nil))
}

// Valid compares in constant time.
func (t *RunTokens) Valid(run domain.RunID, presented string) bool {
	return hmac.Equal([]byte(t.Token(run)), []byte(presented))
}

// operatorPrefix separates the identity of the operator from the token of a run: no run identifier holds a NUL.
const operatorPrefix = "nexus-operator\x00"

// OperatorToken is the identity the operator presents to nexus-dashboard when it hands over what a run sent. It is bound
// to the run like the token of the run, and the pod of the run never receives it nor can derive it.
func (t *RunTokens) OperatorToken(run domain.RunID) string {
	return t.Token(domain.RunID(operatorPrefix + string(run)))
}

// ValidOperator compares in constant time.
func (t *RunTokens) ValidOperator(run domain.RunID, presented string) bool {
	return hmac.Equal([]byte(t.OperatorToken(run)), []byte(presented))
}
