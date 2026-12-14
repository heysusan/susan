package webui_test

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/gplanchat/susan/internal/runs/ui/webui"
)

func get(t *testing.T, path string) (*http.Response, string) {
	t.Helper()
	handler, err := webui.Handler()
	if err != nil {
		t.Fatal(err)
	}
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
	res := rec.Result()
	t.Cleanup(func() { res.Body.Close() })
	body, err := io.ReadAll(res.Body)
	if err != nil {
		t.Fatal(err)
	}
	return res, string(body)
}

func TestServesTheDashboardAtTheRoot(t *testing.T) {
	res, body := get(t, "/")
	if res.StatusCode != http.StatusOK || !strings.Contains(body, "<nexus-run-list>") {
		t.Fatalf("status %d, body %.80q", res.StatusCode, body)
	}
}

func TestServesTheEditorAtEditor(t *testing.T) {
	res, body := get(t, "/editor")
	if res.StatusCode != http.StatusOK || !strings.Contains(body, "<nexus-workflow-editor") {
		t.Fatalf("status %d, body %.80q", res.StatusCode, body)
	}
}

func TestServesTheServersPageAtServers(t *testing.T) {
	res, body := get(t, "/servers")
	if res.StatusCode != http.StatusOK || !strings.Contains(body, "<nexus-servers-page") {
		t.Fatalf("status %d, body %.80q", res.StatusCode, body)
	}
}

func TestServesTheRequestsPageAtRequests(t *testing.T) {
	res, body := get(t, "/requests")
	if res.StatusCode != http.StatusOK || !strings.Contains(body, "<nexus-requests-page") {
		t.Fatalf("status %d, body %.80q", res.StatusCode, body)
	}
}

func TestServesThePageOfARunAtRunsAndItsIdentifier(t *testing.T) {
	res, body := get(t, "/runs/rbrnsdxd2t7t3ku6u")
	if res.StatusCode != http.StatusOK || !strings.Contains(body, "<nexus-run-page") || !strings.Contains(body, `<base href="../">`) {
		t.Fatalf("status %d, body %.200q", res.StatusCode, body)
	}
	for _, path := range []string{"/runs/", "/runs/a/b", "/runs"} {
		if res, _ := get(t, path); res.StatusCode != http.StatusNotFound {
			t.Errorf("%s : status %d, want 404", path, res.StatusCode)
		}
	}
}

func TestServesTheScriptsWithAJavaScriptType(t *testing.T) {
	for _, path := range []string{"/nexus-dashboard.js", "/nexus-workflow-editor.js"} {
		res, body := get(t, path)
		if res.StatusCode != http.StatusOK || !strings.Contains(res.Header.Get("Content-Type"), "javascript") || len(body) == 0 {
			t.Errorf("%s: status %d, type %q, %d bytes", path, res.StatusCode, res.Header.Get("Content-Type"), len(body))
		}
	}
}

func TestTheEditorBundleLoadsNothingFromTheNetwork(t *testing.T) {
	_, body := get(t, "/nexus-workflow-editor.js")
	for _, host := range []string{"cdn.jsdelivr.net", "unpkg.com", "cdnjs.cloudflare.com"} {
		if strings.Contains(body, host) {
			t.Errorf("the editor bundle references %s: its dependencies must be inside the bundle", host)
		}
	}
}

func TestAnUnknownPathIsNotFound(t *testing.T) {
	if res, _ := get(t, "/nope.js"); res.StatusCode != http.StatusNotFound {
		t.Fatalf("status %d", res.StatusCode)
	}
}

func TestEachPageIsServedWithTheEditionOfTheServer(t *testing.T) {
	page := `<!doctype html><html lang="fr" data-edition="solo"><body>page</body></html>`
	files := http.FileServerFS(fstest.MapFS{
		"index.html": {Data: []byte(page)}, "editor.html": {Data: []byte(page)}, "servers.html": {Data: []byte(page)},
		"requests.html": {Data: []byte(page)}, "run.html": {Data: []byte(page)}, "app.js": {Data: []byte(`const edition = 'data-edition="solo"';`)},
	})
	for _, edition := range []webui.Edition{webui.Solo, webui.Nexus} {
		handler := webui.Pages(files, edition, "", "", false)
		for _, path := range []string{"/", "/editor", "/servers", "/requests", "/runs/r1"} {
			rec := httptest.NewRecorder()
			handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
			body := rec.Body.String()
			want := `<html lang="fr" data-edition="` + string(edition) + `">`
			if rec.Code != http.StatusOK || !strings.Contains(body, want) || !strings.HasSuffix(body, "</html>") {
				t.Errorf("%s %s : status %d, body %q", edition, path, rec.Code, body)
			}
			if length := rec.Header().Get("Content-Length"); length != "" && length != strconv.Itoa(len(body)) {
				t.Errorf("%s %s : Content-Length %s for %d bytes", edition, path, length, len(body))
			}
		}
		head := httptest.NewRecorder()
		handler.ServeHTTP(head, httptest.NewRequest(http.MethodHead, "/servers", nil))
		if want := strconv.Itoa(len(page) - len("solo") + len(edition)); head.Header().Get("Content-Length") != want {
			t.Errorf("%s HEAD : Content-Length %s, want %s", edition, head.Header().Get("Content-Length"), want)
		}
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/app.js", nil))
		if !strings.Contains(rec.Body.String(), `data-edition="solo"`) {
			t.Errorf("%s : a script is rewritten: %q", edition, rec.Body.String())
		}
	}
}

func TestEveryBuiltPageCarriesTheEditionMarker(t *testing.T) {
	for _, path := range []string{"/", "/editor", "/servers", "/requests", "/runs/r1"} {
		if _, body := get(t, path); !strings.Contains(body, `data-edition="solo"`) {
			t.Errorf("%s : no edition marker, the page would stay in Solo whatever the server", path)
		}
	}
}

// The names of the files do not change from one build to the next: without Cache-Control, a browser keeps an old bundle by
// heuristic caching after an update. no-cache keeps the cache but makes the browser check Last-Modified first.
func TestEveryFileOfTheFrontendIsRevalidatedBeforeUse(t *testing.T) {
	for _, path := range []string{"/", "/editor", "/requests", "/nexus-dashboard.js", "/nexus-workflow-editor.js"} {
		res, _ := get(t, path)
		if got := res.Header.Get("Cache-Control"); got != "no-cache" {
			t.Errorf("%s: Cache-Control %q, want no-cache", path, got)
		}
	}
}

// Scenario "Adresse du hub par défaut": the built pages carry the default address of the hub, and a server without a
// configured address leaves it as it is.
func TestEachPageIsServedWithTheDefaultHubAddressWhenNoneIsConfigured(t *testing.T) {
	for _, path := range []string{"/", "/editor", "/servers", "/requests", "/runs/r1"} {
		if _, body := get(t, path); !strings.Contains(body, `data-mercure-hub="/.well-known/mercure"`) {
			t.Errorf("%s : no data-mercure-hub=\"/.well-known/mercure\" on the page", path)
		}
	}
}

// Scenario "Adresse du hub configurée": each page is served with the configured address in data-mercure-hub, escaped
// for an HTML attribute; a script that holds the same text is left as it is.
func TestEachPageIsServedWithTheConfiguredHubAddress(t *testing.T) {
	page := `<!doctype html><html lang="fr" data-edition="solo" data-mercure-hub="/.well-known/mercure"><body>page</body></html>`
	script := `const hub = 'data-mercure-hub="/.well-known/mercure"';`
	files := http.FileServerFS(fstest.MapFS{
		"index.html": {Data: []byte(page)}, "editor.html": {Data: []byte(page)}, "servers.html": {Data: []byte(page)},
		"requests.html": {Data: []byte(page)}, "run.html": {Data: []byte(page)}, "app.js": {Data: []byte(script)},
	})
	for hub, want := range map[string]string{
		"": `data-mercure-hub="/.well-known/mercure"`,
		"https://hub.example/.well-known/mercure":  `data-mercure-hub="https://hub.example/.well-known/mercure"`,
		`https://hub.example/"><script>x</script>`: `data-mercure-hub="https://hub.example/&#34;&gt;&lt;script&gt;x&lt;/script&gt;"`,
	} {
		handler := webui.Pages(files, webui.Nexus, hub, "", false)
		for _, path := range []string{"/", "/editor", "/servers", "/requests", "/runs/r1"} {
			rec := httptest.NewRecorder()
			handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
			body := rec.Body.String()
			if rec.Code != http.StatusOK || !strings.Contains(body, `data-edition="nexus" `+want+`>`) {
				t.Errorf("hub %q %s : status %d, body %q, want %s", hub, path, rec.Code, body, want)
			}
			if length := rec.Header().Get("Content-Length"); length != "" && length != strconv.Itoa(len(body)) {
				t.Errorf("hub %q %s : Content-Length %s for %d bytes", hub, path, length, len(body))
			}
		}
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/app.js", nil))
		if rec.Body.String() != script {
			t.Errorf("hub %q : a script is rewritten: %q", hub, rec.Body.String())
		}
	}
}

// Requirement "Drafting run on a loopback host only" (dashboard-ui): a host is local when it is localhost, a name under
// .localhost or a loopback address, whatever the port and the case.
func TestLocalHost(t *testing.T) {
	for _, tc := range []struct {
		host string
		want bool
	}{
		{"localhost:8090", true},
		{"LOCALHOST", true},
		{"susan.localhost", true},
		{"127.0.0.1:8090", true},
		{"127.1.2.3", true},
		{"[::1]:8090", true},
		{"dashboard.nexus.kube.home", false},
		{"192.168.1.10:8090", false},
		{"localhost.example.com", false},
		{"", false},
	} {
		t.Run(tc.host, func(t *testing.T) {
			r := httptest.NewRequest(http.MethodGet, "/", nil)
			r.Host = tc.host
			if got := webui.LocalHost(r); got != tc.want {
				t.Errorf("LocalHost(%q) = %v, want %v", tc.host, got, tc.want)
			}
		})
	}
}

// Scenarios "Page on the workstation" and "Page through the cluster ingress" (dashboard-ui): the page carries
// data-local-writes="true" on a loopback host and "false" through the ingress.
func TestPagesLocalWrites(t *testing.T) {
	page := `<!doctype html><html lang="fr" data-edition="solo" data-local-writes="false"><body>page</body></html>`
	files := http.FileServerFS(fstest.MapFS{"index.html": {Data: []byte(page)}})
	handler := webui.Pages(files, webui.Solo, "", "", false)
	for _, tc := range []struct{ name, host, want string }{
		{"page on the workstation", "127.0.0.1:8090", `data-local-writes="true"`},
		{"page through the cluster ingress", "dashboard.nexus.kube.home", `data-local-writes="false"`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := httptest.NewRequest(http.MethodGet, "/", nil)
			r.Host = tc.host
			rec := httptest.NewRecorder()
			handler.ServeHTTP(rec, r)
			body := rec.Body.String()
			if rec.Code != http.StatusOK || !strings.Contains(body, tc.want) {
				t.Errorf("host %q : status %d, body %q, want %s", tc.host, rec.Code, body, tc.want)
			}
			if length := rec.Header().Get("Content-Length"); length != "" && length != strconv.Itoa(len(body)) {
				t.Errorf("host %q : Content-Length %s for %d bytes", tc.host, length, len(body))
			}
		})
	}
}

// Scenarios "Page behind the sign-in" and "Page through the cluster ingress" (dashboard-ui), "Ingress behind the
// sign-in" and "Ingress without the sign-in" (dashboard-ui, board): off a loopback host, the page carries
// data-local-writes="true" when sso is true and "false" when it is false.
func TestPagesSSO(t *testing.T) {
	page := `<!doctype html><html lang="fr" data-edition="solo" data-local-writes="false"><body>page</body></html>`
	files := http.FileServerFS(fstest.MapFS{"index.html": {Data: []byte(page)}})
	for _, tc := range []struct {
		name string
		sso  bool
		want string
	}{
		{"ingress behind the sign-in", true, `data-local-writes="true"`},
		{"ingress without the sign-in", false, `data-local-writes="false"`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := httptest.NewRequest(http.MethodGet, "/", nil)
			r.Host = "dashboard.nexus.kube.home"
			rec := httptest.NewRecorder()
			webui.Pages(files, webui.Nexus, "", "", tc.sso).ServeHTTP(rec, r)
			body := rec.Body.String()
			if rec.Code != http.StatusOK || !strings.Contains(body, tc.want) {
				t.Errorf("sso %v : status %d, body %q, want %s", tc.sso, rec.Code, body, tc.want)
			}
			if length := rec.Header().Get("Content-Length"); length != "" && length != strconv.Itoa(len(body)) {
				t.Errorf("sso %v : Content-Length %s for %d bytes", tc.sso, length, len(body))
			}
		})
	}
}

// Requirement "Backlog page" (dashboard-ui): the dashboard serves the Backlog page at /backlog, with the content of
// backlog.html and its markers replaced like on every other page.
func TestBacklogPageServed(t *testing.T) {
	page := `<!doctype html><html lang="fr" data-edition="solo" data-mercure-hub="/.well-known/mercure" data-local-writes="false"><body><nexus-backlog-page></nexus-backlog-page></body></html>`
	files := http.FileServerFS(fstest.MapFS{"backlog.html": {Data: []byte(page)}})
	handler := webui.Pages(files, webui.Nexus, "https://hub.example/.well-known/mercure", "", false)
	r := httptest.NewRequest(http.MethodGet, "/backlog", nil)
	r.Host = "localhost:8090"
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, r)
	body := rec.Body.String()
	want := `<html lang="fr" data-edition="nexus" data-mercure-hub="https://hub.example/.well-known/mercure" data-local-writes="true"><body><nexus-backlog-page></nexus-backlog-page>`
	if rec.Code != http.StatusOK || !strings.Contains(body, want) {
		t.Errorf("/backlog : status %d, body %q, want %s", rec.Code, body, want)
	}
	if length := rec.Header().Get("Content-Length"); length != "" && length != strconv.Itoa(len(body)) {
		t.Errorf("/backlog : Content-Length %s for %d bytes", length, len(body))
	}
}

// Requirement "Costs page" (dashboard-ui): the dashboard serves the Costs page at /costs, with the content of costs.html
// and its markers replaced like on every other page.
func TestCostsPageServed(t *testing.T) {
	page := `<!doctype html><html lang="fr" data-edition="solo" data-mercure-hub="/.well-known/mercure" data-local-writes="false"><body><nexus-costs-page></nexus-costs-page></body></html>`
	files := http.FileServerFS(fstest.MapFS{"costs.html": {Data: []byte(page)}})
	handler := webui.Pages(files, webui.Nexus, "https://hub.example/.well-known/mercure", "", false)
	r := httptest.NewRequest(http.MethodGet, "/costs", nil)
	r.Host = "localhost:8090"
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, r)
	body := rec.Body.String()
	want := `<html lang="fr" data-edition="nexus" data-mercure-hub="https://hub.example/.well-known/mercure" data-local-writes="true"><body><nexus-costs-page></nexus-costs-page>`
	if rec.Code != http.StatusOK || !strings.Contains(body, want) {
		t.Errorf("/costs : status %d, body %q, want %s", rec.Code, body, want)
	}
	if length := rec.Header().Get("Content-Length"); length != "" && length != strconv.Itoa(len(body)) {
		t.Errorf("/costs : Content-Length %s for %d bytes", length, len(body))
	}
}

// Requirement "Change board page" (dashboard-ui), scenario "Columns of the board": the dashboard serves the board at
// /board, with the content of board.html and its markers replaced like on every other page.
func TestBoardPageServed(t *testing.T) {
	page := `<!doctype html><html lang="fr" data-edition="solo" data-mercure-hub="/.well-known/mercure" data-local-writes="false"><body><nexus-board-page></nexus-board-page></body></html>`
	files := http.FileServerFS(fstest.MapFS{"board.html": {Data: []byte(page)}})
	handler := webui.Pages(files, webui.Solo, "", "", false)
	r := httptest.NewRequest(http.MethodGet, "/board", nil)
	r.Host = "localhost:8090"
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, r)
	body := rec.Body.String()
	want := `<html lang="fr" data-edition="solo" data-mercure-hub="/.well-known/mercure" data-local-writes="true"><body><nexus-board-page></nexus-board-page>`
	if rec.Code != http.StatusOK || !strings.Contains(body, want) {
		t.Errorf("/board : status %d, body %q, want %s", rec.Code, body, want)
	}
	if length := rec.Header().Get("Content-Length"); length != "" && length != strconv.Itoa(len(body)) {
		t.Errorf("/board : Content-Length %s for %d bytes", length, len(body))
	}
}

// Clients page: the dashboard serves the list of the clients at /clients, with the content of clients.html and its
// markers replaced like on every other page.
func TestClientsPageServed(t *testing.T) {
	page := `<!doctype html><html lang="fr" data-edition="solo" data-mercure-hub="/.well-known/mercure" data-local-writes="false"><body><nexus-clients-page></nexus-clients-page></body></html>`
	files := http.FileServerFS(fstest.MapFS{"clients.html": {Data: []byte(page)}})
	handler := webui.Pages(files, webui.Nexus, "", "", false)
	r := httptest.NewRequest(http.MethodGet, "/clients", nil)
	r.Host = "localhost:8090"
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, r)
	body := rec.Body.String()
	want := `<html lang="fr" data-edition="nexus" data-mercure-hub="/.well-known/mercure" data-local-writes="true"><body><nexus-clients-page></nexus-clients-page>`
	if rec.Code != http.StatusOK || !strings.Contains(body, want) {
		t.Errorf("/clients : status %d, body %q, want %s", rec.Code, body, want)
	}
	if length := rec.Header().Get("Content-Length"); length != "" && length != strconv.Itoa(len(body)) {
		t.Errorf("/clients : Content-Length %s for %d bytes", length, len(body))
	}
}

// Page of a client: the dashboard serves /client?owner=<owner> with the content of client.html and its markers replaced
// like on every other page; the query stays for the page to read.
func TestClientPageServed(t *testing.T) {
	page := `<!doctype html><html lang="fr" data-edition="solo" data-mercure-hub="/.well-known/mercure" data-repo-project="" data-local-writes="false"><body><nexus-client-page></nexus-client-page></body></html>`
	files := http.FileServerFS(fstest.MapFS{"client.html": {Data: []byte(page)}})
	handler := webui.Pages(files, webui.Nexus, "", "", false)
	r := httptest.NewRequest(http.MethodGet, "/client?owner=acme", nil)
	r.Host = "localhost:8090"
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, r)
	body := rec.Body.String()
	want := `<html lang="fr" data-edition="nexus" data-mercure-hub="/.well-known/mercure" data-repo-project="" data-local-writes="true"><body><nexus-client-page></nexus-client-page>`
	if rec.Code != http.StatusOK || !strings.Contains(body, want) {
		t.Errorf("/client : status %d, body %q, want %s", rec.Code, body, want)
	}
	if length := rec.Header().Get("Content-Length"); length != "" && length != strconv.Itoa(len(body)) {
		t.Errorf("/client : Content-Length %s for %d bytes", length, len(body))
	}
}

// The pages carry the public address of the forge in data-forge-url, escaped for HTML; an empty address leaves it empty.
func TestAPageIsServedWithThePublicAddressOfTheForge(t *testing.T) {
	page := `<!doctype html><html lang="fr" data-edition="solo" data-forge-url=""><body>page</body></html>`
	files := http.FileServerFS(fstest.MapFS{"board.html": {Data: []byte(page)}})
	for forge, want := range map[string]string{
		"":                                 `data-forge-url=""`,
		"https://forgejo.example":          `data-forge-url="https://forgejo.example"`,
		`https://f.example/"><script>x</s`: `data-forge-url="https://f.example/&#34;&gt;&lt;script&gt;x&lt;/s"`,
	} {
		rec := httptest.NewRecorder()
		webui.Pages(files, webui.Nexus, "", forge, false).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/board", nil))
		if !strings.Contains(rec.Body.String(), want) {
			t.Errorf("forge %q: body %q, want %s", forge, rec.Body.String(), want)
		}
	}
}

// Requirement "Budget page" (dashboard-ui): the dashboard serves the Budget page at /budget?project=<name>, with the
// content of budget.html and its markers replaced like on every other page; the query stays for the page to read.
func TestBudgetPageServed(t *testing.T) {
	page := `<!doctype html><html lang="fr" data-edition="solo" data-mercure-hub="/.well-known/mercure" data-local-writes="false"><body><nexus-budget-page></nexus-budget-page></body></html>`
	files := http.FileServerFS(fstest.MapFS{"budget.html": {Data: []byte(page)}})
	handler := webui.Pages(files, webui.Nexus, "https://hub.example/.well-known/mercure", "", false)
	r := httptest.NewRequest(http.MethodGet, "/budget?project=acme", nil)
	r.Host = "localhost:8090"
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, r)
	body := rec.Body.String()
	want := `<html lang="fr" data-edition="nexus" data-mercure-hub="https://hub.example/.well-known/mercure" data-local-writes="true"><body><nexus-budget-page></nexus-budget-page>`
	if rec.Code != http.StatusOK || !strings.Contains(body, want) {
		t.Errorf("/budget : status %d, body %q, want %s", rec.Code, body, want)
	}
	if length := rec.Header().Get("Content-Length"); length != "" && length != strconv.Itoa(len(body)) {
		t.Errorf("/budget : Content-Length %s for %d bytes", length, len(body))
	}
}

// A page opened at its file name (/board.html) carries the same attributes as at its short address (/board): without
// them, the board behind the sign-in shows the Solo edition and no launch button.
func TestAPageAtItsFileNameIsServedWithTheAttributesOfItsShortAddress(t *testing.T) {
	page := `<!doctype html><html lang="fr" data-edition="solo" data-local-writes="false"><body>page</body></html>`
	files := http.FileServerFS(fstest.MapFS{"board.html": {Data: []byte(page)}, "run.html": {Data: []byte(page)}})
	for _, path := range []string{"/board.html", "/run.html"} {
		rec := httptest.NewRecorder()
		webui.Pages(files, webui.Nexus, "", "", true).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		body := rec.Body.String()
		if rec.Code != http.StatusOK || !strings.Contains(body, `data-edition="nexus"`) || !strings.Contains(body, `data-local-writes="true"`) {
			t.Errorf("%s : status %d, body %q", path, rec.Code, body)
		}
	}
}
