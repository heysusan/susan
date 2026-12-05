package domain

import "strings"

// IsExternalRepository reports whether a repository name, already checked by the operator, names a repository of an
// external forge (github.com:owner/name or gitlab.com:owner/name).
func IsExternalRepository(repository string) bool {
	return strings.HasPrefix(repository, "github.com:") || strings.HasPrefix(repository, "gitlab.com:")
}
