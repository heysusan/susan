package forgejo

import "github.com/gplanchat/susan/internal/projects/application"

// Environment variables of the adapter. The token and the webhook secret come from a Kubernetes Secret, never from the
// settings file of the project.
const (
	EnvURL           = "FORGEJO_URL"
	EnvToken         = "FORGEJO_TOKEN"
	EnvWebhookSecret = "FORGEJO_WEBHOOK_SECRET"
	// EnvPublicURL is the address of the forge in a browser, when FORGEJO_URL is an address inside the cluster.
	EnvPublicURL = "NEXUS_DASHBOARD_FORGE_PUBLIC_URL"
)

// MissingSettingError means a required variable is empty. Variable names it.
type MissingSettingError struct{ Variable string }

func (*MissingSettingError) Error() string { return "A setting of the Forgejo adapter is missing." }

// FromEnv builds the adapter from the environment of the pod. The server address and the token are required; the webhook
// secret is required too, since a webhook without it is never accepted.
func FromEnv(getenv func(string) string) (*Forge, error) {
	f := &Forge{BaseURL: getenv(EnvURL), PublicURL: getenv(EnvPublicURL), Token: getenv(EnvToken), WebhookSecret: getenv(EnvWebhookSecret)}
	for _, s := range []struct{ name, value string }{{EnvURL, f.BaseURL}, {EnvToken, f.Token}, {EnvWebhookSecret, f.WebhookSecret}} {
		if s.value == "" {
			return nil, &MissingSettingError{Variable: s.name}
		}
	}
	return f, nil
}

var _ application.Forge = (*Forge)(nil)

var _ application.RepositoryLister = (*Forge)(nil)
