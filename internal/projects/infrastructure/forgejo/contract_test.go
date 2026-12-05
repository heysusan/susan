package forgejo_test

import (
	"encoding/json"
	"strconv"
	"testing"

	"github.com/gplanchat/susan/internal/projects/application"
	"github.com/gplanchat/susan/internal/projects/infrastructure/forgecontract"
	"github.com/gplanchat/susan/internal/projects/infrastructure/memory"
)

// forgejoFixture feeds the adapter through the fake server: a pull request becomes a Forgejo pull request and its checks
// become commit statuses, a delivery is signed with the secret of the webhook.
func forgejoFixture(t *testing.T) forgecontract.Fixture {
	forge, f := newFake(t)
	forge.WebhookSecret = secret
	store := memory.New()
	return forgecontract.Fixture{
		Forge: forge, Items: store.Items(), Requests: store.Requests(),
		Seed: func(pr application.PullRequest) {
			f.mu.Lock()
			defer f.mu.Unlock()
			state := "open"
			if !pr.Open {
				state = "closed"
			}
			sha := "sha" + strconv.Itoa(pr.Number)
			replaced := false
			for i, p := range f.pulls[pr.Repository] {
				if int(p["number"].(float64)) == pr.Number {
					f.pulls[pr.Repository][i], replaced = pull(pr.Number, state, pr.Merged, pr.Branch, sha), true
				}
			}
			if !replaced {
				f.pulls[pr.Repository] = append(f.pulls[pr.Repository], pull(pr.Number, state, pr.Merged, pr.Branch, sha))
			}
			f.statuses[sha] = nil
			switch pr.CI {
			case application.CIPassed:
				f.statuses[sha] = []map[string]any{status(1, "ci/build", "success")}
			case application.CIFailed:
				f.statuses[sha] = []map[string]any{status(1, "ci/build", "failure")}
			case application.CIPending:
				f.statuses[sha] = []map[string]any{status(1, "ci/build", "pending")}
			}
		},
		Delivery: func(pr application.PullRequest) application.Webhook {
			state := "open"
			if !pr.Open {
				state = "closed"
			}
			body, _ := json.Marshal(map[string]any{
				"action": "closed", "number": pr.Number,
				"pull_request": map[string]any{"number": pr.Number, "state": state, "merged": pr.Merged, "head": map[string]any{"ref": pr.Branch}},
				"repository":   map[string]any{"full_name": pr.Repository},
			})
			return signed("pull_request", string(body))
		},
		Tamper: func(w application.Webhook) application.Webhook { w.Body = append([]byte(" "), w.Body...); return w },
	}
}

func TestTheForgejoAdapterPassesTheForgeContract(t *testing.T) {
	forgecontract.Run(t, forgejoFixture)
}

func TestTheStatusOfAnItemFollowsForgejoAsItFollowsAnyOtherForge(t *testing.T) {
	forgecontract.RunStatuses(t, forgejoFixture)
}
