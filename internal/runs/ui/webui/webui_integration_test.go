package webui_test

import (
	"net/http"
	"strings"
	"testing"
)

// Scenario "Une seule source de jetons": every page loads prefs.js then positronic.css, so the embedded bundle has to
// serve both files, with a type the browser accepts for a stylesheet and a classic script.
// ponytail: no `//go:build integration` tag, like the other tests of this package: the adapter under test is the
// embedded bundle itself, which needs no outside service, and `go test ./internal/runs/ui/webui/` must run it.
func TestTheBundleServesTheTokenSheetAndThePreferencesScript(t *testing.T) {
	for path, mediaType := range map[string]string{"/positronic.css": "text/css", "/prefs.js": "text/javascript"} {
		res, body := get(t, path)
		if res.StatusCode != http.StatusOK || !strings.HasPrefix(res.Header.Get("Content-Type"), mediaType) || len(body) == 0 {
			t.Errorf("%s: status %d, type %q, %d bytes; want 200, a type that starts with %s, a body", path, res.StatusCode, res.Header.Get("Content-Type"), len(body), mediaType)
		}
	}
}
