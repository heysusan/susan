package forgejo

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"

	"github.com/gplanchat/susan/internal/projects/application"
)

type webhookJSON struct {
	Repository struct {
		FullName string `json:"full_name"`
	} `json:"repository"`
	PullRequest *pullJSON `json:"pull_request"`
}

// Decode checks the signature of a delivery (X-Forgejo-Signature: hex HMAC-SHA256 of the raw body with the secret of the
// webhook), then reads it. A pull request event carries the pull request. A CI result only says that the checks of the
// repository changed: Forgejo 17 sends no "status" event for a commit status (checked on a live instance), its Actions send
// action_run_success and action_run_failure, and "status" stays for the forges that send it. Any other event is ignored. The
// signature is checked before the body is read.
func (f *Forge) Decode(w application.Webhook) (application.WebhookNotice, bool, error) {
	if !f.authentic(w) {
		return application.WebhookNotice{}, false, &application.InvalidWebhookError{Delivery: w.Delivery}
	}
	if !reads(w.Event) {
		return application.WebhookNotice{}, false, nil
	}
	var body webhookJSON
	if err := json.Unmarshal(w.Body, &body); err != nil {
		return application.WebhookNotice{}, false, &RequestError{Op: "decode the webhook", Err: err}
	}
	notice := application.WebhookNotice{Repository: body.Repository.FullName}
	if w.Event == "pull_request" && body.PullRequest != nil {
		p := body.PullRequest
		notice.PullRequest = &application.PullRequest{
			Repository: notice.Repository, Number: p.Number, Branch: p.Head.Ref, Open: p.State == "open", Merged: p.Merged, CI: application.CIUnknown,
		}
	}
	return notice, true, nil
}

func (f *Forge) authentic(w application.Webhook) bool {
	if f.WebhookSecret == "" || w.Signature == "" || len(w.Body) == 0 {
		return false
	}
	got, err := hex.DecodeString(w.Signature)
	if err != nil {
		return false
	}
	mac := hmac.New(sha256.New, []byte(f.WebhookSecret))
	mac.Write(w.Body)
	return hmac.Equal(got, mac.Sum(nil))
}

func reads(event string) bool {
	switch event {
	case "pull_request", "status", "action_run_success", "action_run_failure":
		return true
	}
	return false
}
