// Package randomid is the driven adapter that makes the identifiers of servers.
package randomid

import (
	"crypto/rand"
	"encoding/hex"

	"github.com/gplanchat/susan/internal/servers/domain"
)

// New returns 16 random hexadecimal characters.
func New() domain.ServerID {
	raw := make([]byte, 8)
	_, _ = rand.Read(raw) // since Go 1.24 it does not fail: it ends the process if the system has no randomness
	return domain.ServerID(hex.EncodeToString(raw))
}
