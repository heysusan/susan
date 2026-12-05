package nexusdashboard_test

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/caddyserver/caddy/v2"
	"github.com/caddyserver/caddy/v2/caddyconfig/caddyfile"

	nexusdashboard "github.com/gplanchat/susan/caddy"
)

func TestTheUIModuleIsRegistered(t *testing.T) {
	if _, err := caddy.GetModule("http.handlers.nexus_dashboard_ui"); err != nil {
		t.Fatal(err)
	}
}

func TestTheUIDirectiveTakesNoArgumentAndNoBlock(t *testing.T) {
	if err := new(nexusdashboard.UI).UnmarshalCaddyfile(caddyfile.NewTestDispenser("nexus_dashboard_ui")); err != nil {
		t.Fatalf("the bare directive must be valid: %v", err)
	}
	for name, input := range map[string]string{
		"argument": "nexus_dashboard_ui /editor",
		"block":    "nexus_dashboard_ui {\n\troot web\n}",
	} {
		if err := new(nexusdashboard.UI).UnmarshalCaddyfile(caddyfile.NewTestDispenser(input)); err == nil {
			t.Errorf("a %s must be refused: the directive has nothing to configure", name)
		}
	}
}

func TestTheUIServesTheEmbeddedPages(t *testing.T) {
	ui := new(nexusdashboard.UI)
	if err := ui.Provision(caddy.Context{}); err != nil {
		t.Fatal(err)
	}
	for path, want := range map[string]string{"/": "<nexus-run-list>", "/editor": "<nexus-workflow-editor", "/servers": "<nexus-servers-page"} {
		rec := httptest.NewRecorder()
		err := ui.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil), nil)
		if err != nil || rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), want) {
			t.Errorf("GET %s: err %v, status %d, body %.60q", path, err, rec.Code, rec.Body.String())
		}
	}
}

// Scenario "Adresse du hub par défaut": the Caddy module has no hub setting, so its pages carry the address of the hub
// it serves on its own origin.
func TestTheUIServesThePagesWithTheDefaultHubAddress(t *testing.T) {
	ui := new(nexusdashboard.UI)
	if err := ui.Provision(caddy.Context{}); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"/", "/editor", "/servers", "/requests", "/runs/r1"} {
		rec := httptest.NewRecorder()
		err := ui.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil), nil)
		if err != nil || rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `data-mercure-hub="/.well-known/mercure"`) {
			t.Errorf("GET %s: err %v, status %d, no data-mercure-hub=\"/.well-known/mercure\"", path, err, rec.Code)
		}
	}
}
