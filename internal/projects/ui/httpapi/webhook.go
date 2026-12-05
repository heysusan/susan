package httpapi

import (
	"io"
	"log/slog"
	"net/http"

	"github.com/gplanchat/susan/internal/projects/application"
)

// maxWebhookBody bounds what a delivery may weigh. Forgejo webhooks are small; this refuses a flood before the signature check.
const maxWebhookBody = 5 << 20

// WebhookHandler serves POST /forge/webhook. It reads the raw body, hands it with the headers to the forge adapter (which
// checks the signature), and applies the notice. The headers are those of Forgejo, or of Gitea when they are absent.
func WebhookHandler(sync *application.ForgeSync, log *slog.Logger) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			w.Header().Set("Allow", http.MethodPost)
			http.Error(w, http.StatusText(http.StatusMethodNotAllowed), http.StatusMethodNotAllowed)
			return
		}
		body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxWebhookBody))
		if err != nil {
			writeProblem(w, invalidBody())
			return
		}
		err = sync.HandleWebhook(r.Context(), application.Webhook{
			Event: header(r, "Event"), Delivery: header(r, "Delivery"), Signature: header(r, "Signature"), Body: body,
		})
		switch {
		case err == nil:
			w.WriteHeader(http.StatusNoContent)
		default:
			if p, ok := problemFor(err); ok {
				writeProblem(w, p)
				return
			}
			// The delivery is authentic but handling it failed (the forge could not be read): the next read catches up.
			log.ErrorContext(r.Context(), "webhook not applied", "delivery", header(r, "Delivery"), "error", err, "cause", rootCause(err))
			w.WriteHeader(http.StatusNoContent)
		}
	})
}

// header reads X-Forgejo-<name>, then X-Gitea-<name>: Forgejo sends both families, Gitea only its own.
func header(r *http.Request, name string) string {
	if v := r.Header.Get("X-Forgejo-" + name); v != "" {
		return v
	}
	return r.Header.Get("X-Gitea-" + name)
}
