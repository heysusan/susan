package httpapi_test

import (
	"bytes"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gplanchat/susan/internal/projects/application"
	"github.com/gplanchat/susan/internal/projects/infrastructure/memory"
	"github.com/gplanchat/susan/internal/projects/ui/httpapi"
)

func TestAnAuthenticWebhookIsAppliedAndABadSignatureIsRefusedWithoutChangingAnyState(t *testing.T) {
	forge := memory.NewForge()
	sync := &application.ForgeSync{Forge: forge, Now: func() time.Time { return now }}
	logs := &bytes.Buffer{}
	srv := httptest.NewServer(httpapi.WebhookHandler(sync, slog.New(slog.NewTextHandler(logs, nil))))
	defer srv.Close()
	merged := application.PullRequest{Repository: "o/r", Number: 7, Branch: "add-auth", Open: false, Merged: true}
	w := forge.Delivery(merged)
	post := func(signature string) *http.Response {
		req, _ := http.NewRequest("POST", srv.URL, bytes.NewReader(w.Body))
		req.Header.Set("X-Forgejo-Event", w.Event)
		req.Header.Set("X-Forgejo-Delivery", "d-1")
		req.Header.Set("X-Forgejo-Signature", signature)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		return resp
	}

	bad := post("forged")
	bad.Body.Close()
	if bad.StatusCode != 401 {
		t.Fatalf("signature fausse : %d", bad.StatusCode)
	}
	if _, ok := sync.ByBranch("o/r", "add-auth"); ok {
		t.Fatal("un webhook refusé a changé l'état")
	}
	good := post("valid")
	good.Body.Close()
	if pr, ok := sync.ByBranch("o/r", "add-auth"); good.StatusCode != 204 || !ok || !pr.Merged {
		t.Fatalf("webhook authentique : %d, PR %+v", good.StatusCode, pr)
	}
	get, _ := http.Get(srv.URL)
	get.Body.Close()
	if get.StatusCode != 405 {
		t.Errorf("GET : %d", get.StatusCode)
	}
}

// Gitea signs with X-Gitea-* headers only; Forgejo sends both families. The same handler serves both forges.
func TestAGiteaWebhookIsReadFromItsOwnHeaders(t *testing.T) {
	forge := memory.NewForge()
	sync := &application.ForgeSync{Forge: forge, Now: func() time.Time { return now }}
	srv := httptest.NewServer(httpapi.WebhookHandler(sync, slog.New(slog.NewTextHandler(&bytes.Buffer{}, nil))))
	defer srv.Close()
	w := forge.Delivery(application.PullRequest{Repository: "o/r", Number: 8, Branch: "from-gitea", Open: true})
	req, _ := http.NewRequest("POST", srv.URL, bytes.NewReader(w.Body))
	req.Header.Set("X-Gitea-Event", w.Event)
	req.Header.Set("X-Gitea-Delivery", "g-1")
	req.Header.Set("X-Gitea-Signature", "valid")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if _, ok := sync.ByBranch("o/r", "from-gitea"); resp.StatusCode != 204 || !ok {
		t.Fatalf("webhook Gitea : %d, PR connue : %v", resp.StatusCode, ok)
	}
}
