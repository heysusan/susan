package application

import (
	"context"
	"time"
)

// ForgeRepository is a repository of the cluster forge, as the forge lists it. FullName is "owner/name", the name under which
// the dashboard shows a project.
type ForgeRepository struct {
	Owner, Name, FullName string
	Private, Archived     bool
	Mirror, Empty         bool
	DefaultBranch         string
	UpdatedAt             time.Time // last update the forge reports; zero when it does not
}

// RepositoryLister is the driven port that lists every repository the forge shows to the dashboard: with the token of the site
// administrator, the private repositories of every user and organisation, archived ones and mirrors included.
type RepositoryLister interface {
	Repositories(ctx context.Context) ([]ForgeRepository, error)
}
