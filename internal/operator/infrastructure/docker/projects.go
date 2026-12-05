package docker

import (
	"context"
	"slices"
	"strings"

	"github.com/gplanchat/susan/internal/operator/application"
)

// ConfiguredProjects is the list of the projects of NEXUS_OPERATOR_PROJECTS, with their repository.
type ConfiguredProjects []application.ProjectRepository

// Projects returns the configured projects sorted by name.
func (c ConfiguredProjects) Projects(context.Context) ([]application.ProjectRepository, error) {
	return slices.SortedFunc(slices.Values(c), func(a, b application.ProjectRepository) int {
		return strings.Compare(a.Name, b.Name)
	}), nil
}
