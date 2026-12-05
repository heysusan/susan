//go:build realforgejo

package forgejo_test

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gplanchat/susan/internal/projects/application"
	"github.com/gplanchat/susan/internal/projects/infrastructure/forgejo"
)

// Test de contrat avec une instance Forgejo jetable (tâche 7.5), à relancer à chaque version de Forgejo :
//
//	docker run -d --name fj --network host -e USER_UID=1000 -e USER_GID=1000 \
//	  -e FORGEJO__database__DB_TYPE=sqlite3 -e FORGEJO__security__INSTALL_LOCK=true \
//	  -e FORGEJO__server__HTTP_PORT=13000 -e FORGEJO__server__ROOT_URL=http://127.0.0.1:13000/ \
//	  -e FORGEJO__webhook__ALLOWED_HOST_LIST=loopback codeberg.org/forgejo/forgejo:17
//	docker exec -u 1000 fj forgejo admin user create --admin --username tester --password 'Tester-pass-1' \
//	  --email tester@example.test --must-change-password=false
//	FORGEJO_URL=http://127.0.0.1:13000 FORGEJO_ADMIN=tester:Tester-pass-1 \
//	  go test -tags realforgejo -run RealForgejo ./internal/projects/infrastructure/forgejo

type live struct {
	t    *testing.T
	base string
	auth string
}

func (l *live) call(auth, method, path string, body any) (int, []byte) {
	l.t.Helper()
	var reader io.Reader
	if body != nil {
		raw, _ := json.Marshal(body)
		reader = bytes.NewReader(raw)
	}
	req, _ := http.NewRequest(method, l.base+"/api/v1"+path, reader)
	req.Header.Set("Authorization", auth)
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		l.t.Fatal(err)
	}
	defer resp.Body.Close()
	out, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, out
}

func (l *live) must(auth, method, path string, body any) []byte {
	l.t.Helper()
	code, out := l.call(auth, method, path, body)
	if code/100 != 2 {
		l.t.Fatalf("%s %s : %d %s", method, path, code, out)
	}
	return out
}

func newLive(t *testing.T) (*live, string, string) {
	t.Helper()
	base, admin := os.Getenv("FORGEJO_URL"), os.Getenv("FORGEJO_ADMIN")
	if base == "" || admin == "" {
		t.Skip("FORGEJO_URL et FORGEJO_ADMIN ne sont pas définis")
	}
	l := &live{t: t, base: base, auth: "Basic " + base64.StdEncoding.EncodeToString([]byte(admin))}
	user, _, _ := strings.Cut(admin, ":")
	stamp := time.Now().Format("150405.000000")
	token := func(scopes ...string) string {
		var tok struct {
			Sha1 string `json:"sha1"`
		}
		_ = json.Unmarshal(l.must(l.auth, "POST", "/users/"+user+"/tokens", map[string]any{"name": "t-" + stamp + "-" + scopes[0], "scopes": scopes}), &tok)
		return "token " + tok.Sha1
	}
	rw := token("write:repository", "write:user")
	repo := "demo-" + strings.ReplaceAll(stamp, ".", "")
	l.must(rw, "POST", "/user/repos", map[string]any{"name": repo, "auto_init": true, "default_branch": "main"})
	return l, user + "/" + repo, rw + "|" + token("read:repository")
}

func (l *live) openPR(rw, repo, branch string) (number int, sha string) {
	l.t.Helper()
	l.must(rw, "POST", "/repos/"+repo+"/contents/"+branch+".txt", map[string]any{"branch": "main", "new_branch": branch, "content": base64.StdEncoding.EncodeToString([]byte(branch)), "message": branch})
	var pr struct {
		Number int `json:"number"`
		Head   struct {
			SHA string `json:"sha"`
		} `json:"head"`
	}
	_ = json.Unmarshal(l.must(rw, "POST", "/repos/"+repo+"/pulls", map[string]any{"head": branch, "base": "main", "title": branch}), &pr)
	return pr.Number, pr.Head.SHA
}

func TestRealForgejoReadsTheStateOfAPullRequestAndItsChecksWithAReadOnlyToken(t *testing.T) {
	l, repo, tokens := newLive(t)
	rw, ro, _ := strings.Cut(tokens, "|")
	forge := &forgejo.Forge{BaseURL: l.base, Token: strings.TrimPrefix(ro, "token ")}
	number, sha := l.openPR(rw, repo, "feature/add-auth")
	ctx := context.Background()

	pr, err := forge.PullRequest(ctx, repo, number)
	if err != nil || !pr.Open || pr.Merged || pr.Branch != "feature/add-auth" || pr.CI != application.CIPending {
		t.Fatalf("PR ouverte sans statut : %+v (%v)", pr, err)
	}

	// Point confirmé : Forgejo 17 liste les statuts du plus ancien au plus récent ; le plus récent de chaque contexte compte.
	l.must(rw, "POST", "/repos/"+repo+"/statuses/"+sha, map[string]any{"state": "pending", "context": "ci/build"})
	l.must(rw, "POST", "/repos/"+repo+"/statuses/"+sha, map[string]any{"state": "success", "context": "ci/build"})
	if pr, _ := forge.PullRequest(ctx, repo, number); pr.CI != application.CIPassed {
		t.Errorf("pending puis success : %q", pr.CI)
	}
	l.must(rw, "POST", "/repos/"+repo+"/statuses/"+sha, map[string]any{"state": "failure", "context": "ci/lint"})
	if pr, _ := forge.PullRequest(ctx, repo, number); pr.CI != application.CIFailed {
		t.Errorf("un échec sur un autre contexte : %q", pr.CI)
	}
	l.must(rw, "POST", "/repos/"+repo+"/statuses/"+sha, map[string]any{"state": "success", "context": "ci/lint"})
	if pr, _ := forge.PullRequest(ctx, repo, number); pr.CI != application.CIPassed {
		t.Errorf("l'échec est remplacé : %q", pr.CI)
	}

	open, err := forge.OpenPullRequests(ctx, repo)
	if err != nil || len(open) != 1 || open[0].Number != number {
		t.Fatalf("PR ouvertes : %+v (%v)", open, err)
	}

	// Le jeton de lecture ne peut rien écrire : le port n'a besoin d'aucun droit d'écriture.
	if code, _ := l.call(ro, "POST", "/repos/"+repo+"/pulls/"+itoa(number)+"/merge", map[string]any{"Do": "merge"}); code != 403 && code != 401 {
		t.Errorf("fusion avec le jeton de lecture : %d", code)
	}

	l.must(rw, "POST", "/repos/"+repo+"/pulls/"+itoa(number)+"/merge", map[string]any{"Do": "merge"})
	merged, err := forge.PullRequest(ctx, repo, number)
	if err != nil || merged.Open || !merged.Merged {
		t.Fatalf("PR fusionnée : %+v (%v)", merged, err)
	}
	n2, _ := l.openPR(rw, repo, "feature/other")
	l.must(rw, "PATCH", "/repos/"+repo+"/pulls/"+itoa(n2), map[string]any{"state": "closed"})
	closed, _ := forge.PullRequest(ctx, repo, n2)
	if closed.Open || closed.Merged {
		t.Errorf("PR fermée sans fusion : %+v", closed)
	}
	if open, _ := forge.OpenPullRequests(ctx, repo); len(open) != 0 {
		t.Errorf("PR encore ouvertes : %+v", open)
	}
}

func TestRealForgejoWebhooksCarryAVerifiableSignatureAndTheMergeField(t *testing.T) {
	l, repo, tokens := newLive(t)
	rw, _, _ := strings.Cut(tokens, "|")
	forge := &forgejo.Forge{BaseURL: l.base, WebhookSecret: "s3cr3t"}
	var mu sync.Mutex
	var got []application.Webhook
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		mu.Lock()
		got = append(got, application.Webhook{Event: r.Header.Get("X-Forgejo-Event"), Delivery: r.Header.Get("X-Forgejo-Delivery"), Signature: r.Header.Get("X-Forgejo-Signature"), Body: body})
		mu.Unlock()
	}))
	defer srv.Close()
	// ALLOWED_HOST_LIST vaut « external » par défaut : cette instance doit l'ouvrir au loopback (confirmé).
	l.must(rw, "POST", "/repos/"+repo+"/hooks", map[string]any{"type": "forgejo", "active": true, "events": []string{"pull_request", "push"}, "config": map[string]string{"url": srv.URL, "content_type": "json", "secret": "s3cr3t"}})
	number, _ := l.openPR(rw, repo, "feature/add-auth")
	l.must(rw, "POST", "/repos/"+repo+"/pulls/"+itoa(number)+"/merge", map[string]any{"Do": "merge"})

	var opened, merged bool
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) && !(opened && merged) {
		time.Sleep(200 * time.Millisecond)
		mu.Lock()
		deliveries := append([]application.Webhook(nil), got...)
		mu.Unlock()
		for _, w := range deliveries {
			notice, ok, err := forge.Decode(w)
			if err != nil {
				t.Fatalf("livraison %s (%s) refusée : %v", w.Event, w.Delivery, err)
			}
			if !ok || notice.PullRequest == nil {
				continue
			}
			if notice.PullRequest.Open && notice.PullRequest.Branch == "feature/add-auth" {
				opened = true
			}
			if !notice.PullRequest.Open && notice.PullRequest.Merged && notice.Repository == repo {
				merged = true
			}
		}
	}
	if !opened || !merged {
		t.Fatalf("ouverture reçue : %v, fusion reçue : %v", opened, merged)
	}
	tampered := got[0]
	tampered.Body = append([]byte(" "), tampered.Body...)
	if _, _, err := forge.Decode(tampered); err == nil {
		t.Error("un corps modifié est accepté")
	}
}

func itoa(n int) string {
	raw, _ := json.Marshal(n)
	return string(raw)
}

func TestRealForgejoASiteAdminReadTokenListsThePrivateAndArchivedRepositoriesOfAnotherUser(t *testing.T) {
	l, _, tokens := newLive(t)
	_, ro, _ := strings.Cut(tokens, "|")
	stamp := strings.ReplaceAll(time.Now().Format("150405.000000"), ".", "")
	other := "other-" + stamp
	l.must(l.auth, "POST", "/admin/users", map[string]any{"username": other, "email": other + "@example.test", "password": "Other-pass-1", "must_change_password": false})
	l.must(l.auth, "POST", "/admin/users/"+other+"/repos", map[string]any{"name": "secret", "private": true, "auto_init": true, "default_branch": "main"})
	l.must(l.auth, "POST", "/admin/users/"+other+"/repos", map[string]any{"name": "old", "private": true})
	l.must(l.auth, "PATCH", "/repos/"+other+"/old", map[string]any{"archived": true})

	forge := &forgejo.Forge{BaseURL: l.base, Token: strings.TrimPrefix(ro, "token ")}
	repos, err := forge.Repositories(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	found := map[string]application.ForgeRepository{}
	for _, r := range repos {
		found[r.FullName] = r
	}
	secret, ok := found[other+"/secret"]
	if !ok || !secret.Private || secret.Owner != other || secret.Name != "secret" || secret.DefaultBranch != "main" || secret.Empty {
		t.Errorf("private repository of another user: %+v (listed: %v)", secret, ok)
	}
	old, ok := found[other+"/old"]
	if !ok || !old.Archived || !old.Empty {
		t.Errorf("archived empty repository of another user: %+v (listed: %v)", old, ok)
	}
}
