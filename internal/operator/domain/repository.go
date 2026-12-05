package domain

import "regexp"

// repositoryForm is the rule shared with nexusadm (nexus/cmd/nexusctl/testdata/repository-forms.json holds the cases). A
// segment cannot start with a dot, which refuses "..", "." and hidden names.
var repositoryForm = regexp.MustCompile(`^((github\.com|gitlab\.com):)?([A-Za-z0-9_-][A-Za-z0-9._-]*/[A-Za-z0-9_-][A-Za-z0-9._-]*)$`)

// RepositoryName is the repository of a project: owner/name on the Forgejo of the cluster, or github.com:owner/name and
// gitlab.com:owner/name on an external forge.
type RepositoryName struct{ forge, path string }

// ParseRepository checks the form of a repository name.
func ParseRepository(s string) (RepositoryName, error) {
	m := repositoryForm.FindStringSubmatch(s)
	if m == nil {
		return RepositoryName{}, &InvalidRepositoryError{Repository: s}
	}
	return RepositoryName{forge: m[2], path: m[3]}, nil
}

// Forge is "" for the Forgejo of the cluster, otherwise the host of the external forge.
func (r RepositoryName) Forge() string { return r.forge }

// External reports a repository of an external forge.
func (r RepositoryName) External() bool { return r.forge != "" }

// String returns the repository as given.
func (r RepositoryName) String() string {
	if r.forge == "" {
		return r.path
	}
	return r.forge + ":" + r.path
}
