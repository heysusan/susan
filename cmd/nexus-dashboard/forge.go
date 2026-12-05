package main

import (
	"github.com/gplanchat/susan/internal/projects/application"
	"github.com/gplanchat/susan/internal/projects/infrastructure/forgejo"
)

// forgeFromEnv picks the forge from the environment. Without FORGEJO_URL the dashboard runs with no forge: runs, questions
// and answers work, pull requests are not followed. With it, the Forgejo adapter needs its token and webhook secret; the
// same adapter serves Gitea, whose API v1 routes are the same.
func forgeFromEnv(getenv func(string) string) (application.Forge, error) {
	if getenv(forgejo.EnvURL) == "" {
		return application.NoForge{}, nil
	}
	return forgejo.FromEnv(getenv)
}
