package application

import "context"

// ProjectRepository is a project of the operator and the repository it holds; Repository is empty when it has none.
// FullName is the full name of the repository the registry annotates on a project created from its repository; empty for
// a project recorded before the annotation.
type ProjectRepository struct {
	Name       string
	Repository string
	FullName   string
}

// ProjectSource lists the projects of the operator with their repository.
type ProjectSource interface {
	Projects(ctx context.Context) ([]ProjectRepository, error)
}
