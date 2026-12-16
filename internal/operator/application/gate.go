package application

import (
	"context"
	"slices"

	"github.com/gplanchat/susan/internal/operator/domain"
)

// GateAccount is the account of the forge that alone merges into the default branch of a gated project.
const GateAccount = "nexus-gate"

// EnsureGate gives GateAccount the merge of the repository of a gated project and protects its default branch.
func (p *Preparer) EnsureGate(ctx context.Context, project domain.ProjectID, repository domain.RepositoryName) error {
	if repository.External() || !slices.Contains(p.GateProjects, project) {
		return nil
	}
	name := repository.String()
	if err := p.Forge.AddCollaborator(ctx, name, GateAccount); err != nil {
		return &GateSetupError{Project: project, Err: err}
	}
	branch, err := p.Forge.DefaultBranch(ctx, name)
	if err != nil {
		return &GateSetupError{Project: project, Err: err}
	}
	if err := p.Forge.ProtectBranch(ctx, name, branch, GateAccount); err != nil {
		return &GateSetupError{Project: project, Err: err}
	}
	return nil
}
