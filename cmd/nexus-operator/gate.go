package main

import (
	"context"
	"log/slog"
	"time"

	"github.com/gplanchat/susan/internal/operator/application"
	"github.com/gplanchat/susan/internal/operator/domain"
)

// gateEnsurer gives the gate account the merge of the repository of a gated project.
type gateEnsurer interface {
	EnsureGate(ctx context.Context, project domain.ProjectID, repository domain.RepositoryName) error
}

// ensureGateAtStart sets the gate on the repository of each project of the operator.
// The whole pass runs under a timeout that stays under 60 s. A failure is logged and the next project is still served.
func ensureGateAtStart(ctx context.Context, g gateEnsurer, list application.ProjectSource, log *slog.Logger) {
	// 59 s, not 60 s: the deadline is counted from inside the call, so a 60 s timeout ends past 60 s from the caller's start.
	ctx, cancel := context.WithTimeout(ctx, 59*time.Second)
	defer cancel()
	projects, err := list.Projects(ctx)
	if err != nil {
		log.Warn("the projects could not be listed, no gate was set", "cause", err)
		return
	}
	for _, p := range projects {
		repository, err := domain.ParseRepository(p.Repository)
		if err != nil {
			log.Warn("the repository of a project is not valid, its gate was not set", "project", p.Name, "cause", err)
			continue
		}
		if err := g.EnsureGate(ctx, domain.ProjectID(p.Name), repository); err != nil {
			log.Warn("the gate of a project could not be set", "project", p.Name, "cause", err)
		}
	}
}

// dockerGateAtStart sets the gate of the gated projects at the start of the docker engine, with the admin token of the
// forge (dockerGate). Without that token or without a forge, it sets nothing.
func dockerGateAtStart(ctx context.Context, cfg DockerConfig, list application.ProjectSource, readFile func(string) ([]byte, error), log *slog.Logger) error {
	merger, err := forgeAdapter(cfg.Forge, readFile)
	if err != nil {
		return err
	}
	if g := dockerGate(cfg, merger, readFile, log); g != nil {
		ensureGateAtStart(ctx, g, list, log)
	}
	return nil
}
