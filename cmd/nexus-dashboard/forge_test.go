package main

import (
	"errors"
	"testing"

	"github.com/gplanchat/susan/internal/projects/application"
	"github.com/gplanchat/susan/internal/projects/infrastructure/forgejo"
)

// The forge is optional: without FORGEJO_URL the dashboard runs with no forge. Once the address is given, the token and
// the webhook secret become required, so a half configured forge is never mistaken for none.
func TestTheForgeIsOptionalButAHalfConfiguredOneIsRefused(t *testing.T) {
	f, err := forgeFromEnv(env(nil))
	if _, ok := f.(application.NoForge); err != nil || !ok {
		t.Fatalf("sans forge : %T, %v", f, err)
	}
	_, err = forgeFromEnv(env(map[string]string{forgejo.EnvURL: "https://forge.example"}))
	var missing *forgejo.MissingSettingError
	if !errors.As(err, &missing) || missing.Variable != forgejo.EnvToken {
		t.Fatalf("forge à moitié réglée : %v", err)
	}
	f, err = forgeFromEnv(env(map[string]string{forgejo.EnvURL: "https://forge.example", forgejo.EnvToken: "t", forgejo.EnvWebhookSecret: "s"}))
	if _, ok := f.(*forgejo.Forge); err != nil || !ok {
		t.Fatalf("forge réglée : %T, %v", f, err)
	}
}

// Requirement "End of the configured list of repositories", scenario "Leftover variable": a leftover
// NEXUS_DASHBOARD_REPOSITORIES without FORGEJO_URL starts the dashboard without forge and without error.
func TestALeftoverRepositoriesSettingIsIgnored(t *testing.T) {
	f, err := forgeFromEnv(env(map[string]string{"NEXUS_DASHBOARD_REPOSITORIES": "gplanchat/park"}))
	if _, ok := f.(application.NoForge); err != nil || !ok {
		t.Fatalf("variable restante : %T, %v", f, err)
	}
}
