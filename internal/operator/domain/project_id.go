package domain

import (
	"io"
	"regexp"
	"strings"
)

// AttributedPrefix starts the id the operator attributes to a project created from a repository. The id is short and
// immutable, recorded in the registry with the repository, and never derived from it.
const AttributedPrefix = "prj-"

const (
	base36         = "0123456789abcdefghijklmnopqrstuvwxyz"
	attributedSize = 8
	// unbiased is the largest multiple of 36 a byte reaches: a byte at or above it is drawn again, so that every character
	// is as likely as any other.
	unbiased = 256 - 256%len(base36)
)

var attributedID = regexp.MustCompile(`^prj-[0-9a-z]{8}$`)

// ProjectIDUnavailableError means the randomness gave no bytes for a new project id. The cause is chained.
type ProjectIDUnavailableError struct{ Err error }

func (*ProjectIDUnavailableError) Error() string {
	return "No random bytes were available to attribute a project id."
}

func (e *ProjectIDUnavailableError) Unwrap() error { return e.Err }

// NewProjectID draws a new attributed id, prj- and 8 lowercase base36 characters, from random (crypto/rand.Reader in
// production, a fixed reader in the tests). Uniqueness is the registry's: the caller draws again on a collision.
func NewProjectID(random io.Reader) (ProjectID, error) {
	out := make([]byte, 0, attributedSize)
	one := make([]byte, 1)
	for len(out) < attributedSize {
		if _, err := io.ReadFull(random, one); err != nil {
			return "", &ProjectIDUnavailableError{Err: err}
		}
		if int(one[0]) >= unbiased {
			continue
		}
		out = append(out, base36[int(one[0])%len(base36)])
	}
	return ProjectID(AttributedPrefix + string(out)), nil
}

// IsAttributedProjectID tells an id the operator attributed from a name given by hand.
func IsAttributedProjectID(name string) bool { return attributedID.MatchString(name) }

// HasAttributedPrefix tells a name that starts like an attributed id: a project named by hand does not take it.
func HasAttributedPrefix(name string) bool { return strings.HasPrefix(name, AttributedPrefix) }
