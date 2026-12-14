package httpapi_test

import (
	"log/slog"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"github.com/gplanchat/susan/internal/projects/ui/httpapi"
)

const signInDetail = "Changing a budget cap needs the dashboard on localhost or behind the Forgejo sign-in. Open the dashboard on localhost, or ask the administrator to enable the sign-in."

var capChange = map[string]any{"tokens": 1000}

// localOrSignedIn stands for the LocalWrites of the dashboard: the loopback hosts and the ingress behind the sign-in
// write, any other host does not.
func localOrSignedIn(r *http.Request) bool {
	switch r.Host {
	case "localhost:8090", "127.0.0.1:8090", ingress:
		return true
	}
	return false
}

// signedIn stands for signedInAuthor of the dashboard, which reads the headers of oauth2-proxy and is set as Author only
// with the sign-in (NEXUS_DASHBOARD_SSO).
func signedIn(r *http.Request) *httpapi.Author {
	email := strings.TrimSpace(r.Header.Get("X-Auth-Request-Email"))
	if email == "" {
		return nil
	}
	name := strings.TrimSpace(r.Header.Get("X-Auth-Request-User"))
	if name == "" {
		name = email
	}
	return &httpapi.Author{Name: name, Email: email}
}

// newBudgetWriterRig serves the service of newBudgetRig through a server whose LocalWrites is localOrSignedIn and
// whose Author is the given one: signedIn with the sign-in, nil without.
func newBudgetWriterRig(t *testing.T, author func(*http.Request) *httpapi.Author) (*rig, *fakeBudgets) {
	t.Helper()
	r, b := newBudgetRig(t)
	server := httpapi.NewServer(r.svc, tokens{}, r.relay, slog.New(slog.NewTextHandler(r.logs, nil)))
	server.LocalWrites = localOrSignedIn
	server.Author = author
	r.srv = httptest.NewServer(server.Handler())
	t.Cleanup(r.srv.Close)
	return r, b
}

func assertAuthor(t *testing.T, r *rig, b *fakeBudgets, want, host string, body any, headers ...string) {
	t.Helper()
	status, out := r.onHost(t, host, "PUT", "/projects/acme/budget", body, headers...)
	if status != 200 {
		t.Fatalf("PUT /projects/acme/budget on %s: %d %s, want 200", host, status, out)
	}
	if !reflect.DeepEqual(b.authors, []string{want}) {
		t.Errorf("the operator received the authors %q, want [%s]", b.authors, want)
	}
}

func assertNothingSent(t *testing.T, b *fakeBudgets) {
	t.Helper()
	if len(b.authors) != 0 {
		t.Errorf("the operator received %d cap changes, want none", len(b.authors))
	}
}

// Spec dashboard-api « Who writes a budget », scenario « Dashboard opened on loopback ».
func TestBudgetWriterLoopback(t *testing.T) {
	r, b := newBudgetWriterRig(t, nil)
	assertAuthor(t, r, b, "local", workstation, capChange)
}

// Spec dashboard-api « Who writes a budget », scenario « Port-forward on nexus ».
func TestBudgetWriterPortForward(t *testing.T) {
	r, b := newBudgetWriterRig(t, nil)
	assertAuthor(t, r, b, "local", "localhost:8090", capChange)
}

// Spec dashboard-api « Who writes a budget », scenario « Dashboard behind the sign-in »: the author is the signed-in
// person that the headers of the sign-in name, never the author of the body.
func TestBudgetWriterBehindTheSignIn(t *testing.T) {
	r, b := newBudgetWriterRig(t, signedIn)
	assertAuthor(t, r, b, "mallory", ingress, map[string]any{"tokens": 1000, "author": "eve"},
		"X-Auth-Request-User", "mallory", "X-Auth-Request-Email", "mallory@example.org")
}

// Spec dashboard-api « Who writes a budget », scenario « Sign-in without an identity »: with the sign-in on and no
// header of it, the author is local.
func TestBudgetWriterSignInWithoutIdentity(t *testing.T) {
	r, b := newBudgetWriterRig(t, signedIn)
	assertAuthor(t, r, b, "local", ingress, capChange)
}

// Spec dashboard-api « Who writes a budget », scenario « Host without the sign-in ».
func TestBudgetWriterWithoutTheSignIn(t *testing.T) {
	r, b := newBudgetWriterRig(t, nil)

	status, body := r.onHost(t, "dashboard:8090", "PUT", "/projects/acme/budget", capChange)

	p := problemOf(t, status, body, 403, "sign_in_required")
	if p["title"] != "Sign-in required" || p["detail"] != signInDetail {
		t.Errorf("title %v detail %v, want the sign-in problem of the budget route", p["title"], p["detail"])
	}
	assertNothingSent(t, b)
}

// Spec dashboard-api « Who writes a budget », scenario « Author in the body or in a header without the sign-in »: without
// the sign-in the dashboard sets no Author, so neither the body nor the headers name the author.
func TestBudgetWriterAuthorOfTheClientIgnored(t *testing.T) {
	r, b := newBudgetWriterRig(t, nil)
	assertAuthor(t, r, b, "local", "localhost:8090", map[string]any{"tokens": 1000, "author": "mallory"},
		"X-Auth-Request-User", "mallory", "X-Auth-Request-Email", "mallory@example.org")
}

// Spec dashboard-api « Cross-site budget write answered 403 », scenario « Loopback call from another site ».
func TestBudgetWriterLoopbackFromAnotherSite(t *testing.T) {
	r, b := newBudgetWriterRig(t, nil)

	status, body := r.onHost(t, "localhost:8090", "PUT", "/projects/acme/budget", capChange, "Origin", "https://evil.example")

	problemOf(t, status, body, 403, "cross_site_request")
	assertNothingSent(t, b)
}

// Spec dashboard-api « Cross-site budget write answered 403 », scenario « Form of another site ».
func TestBudgetWriterCrossSite(t *testing.T) {
	r, b := newBudgetWriterRig(t, nil)

	status, body := r.onHost(t, "localhost:8090", "PUT", "/projects/acme/budget", capChange, "Sec-Fetch-Site", "cross-site")

	problemOf(t, status, body, 403, "cross_site_request")
	assertNothingSent(t, b)
}
