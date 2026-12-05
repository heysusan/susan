package main

import (
	"bytes"
	"context"
	"log"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Scenario "Valeurs des entrées". Every input is treated as sensitive: susan has no way to tell which are. The value
// and the client token, read from a susan/config.json in 0600, are searched in everything the process writes:
// standard output, standard error, the log package and slog.
func TestSensitiveValuesAreNowhereInTheOutputOrTheJournal(t *testing.T) {
	const value = "s3cr3t"
	var journal bytes.Buffer
	log.SetOutput(&journal)
	slog.SetDefault(slog.New(slog.NewTextHandler(&journal, &slog.HandlerOptions{Level: slog.LevelDebug})))
	t.Cleanup(func() { log.SetOutput(os.Stderr); slog.SetDefault(slog.Default()) })

	submit := []string{"submit", "--project", "p", "--workflow", "w", "--input", "api_key=" + value}
	asJSON := append(submit[:len(submit):len(submit)], "--output", "json")
	notStarted := problemReply(502, "run_not_started", map[string]any{
		"refusal": map[string]string{"code": "credentials_missing", "title": "Les identifiants du projet manquent.", "hint": "Ajoutez-les au projet."},
	})
	// A dashboard that does not follow the contract and repeats the request in its answers.
	echo := jsonReply(500, "internal error: "+value+" "+testToken)
	for _, c := range []struct {
		name   string
		routes map[string]reply
		args   []string
	}{
		{"201, text", map[string]reply{"POST /api/runs": started201(t, "item-abc", true)}, submit},
		{"201, json", map[string]reply{"POST /api/runs": started201(t, "item-abc", true)}, asJSON},
		{"502 run_not_started, text", map[string]reply{"POST /api/runs": notStarted}, submit},
		{"502 run_not_started, json", map[string]reply{"POST /api/runs": notStarted}, asJSON},
		{"500 that echoes", map[string]reply{"POST /api/runs": echo}, submit},
		{"watch", events(started + completed), []string{"watch", "wr-7f3a"}},
		{"usage", map[string]reply{"GET /api/operator/v1/usage": jsonReply(200, string(example(t, "usage.json")))}, []string{"usage", "--project", "p"}},
		{"usage error", nil, append(submit[:len(submit):len(submit)], "--bogus")},
		{"input given twice", nil, append(submit[:len(submit):len(submit)], "--input", "api_key="+value)},
	} {
		t.Run(c.name, func(t *testing.T) {
			d, deps, out, errOut := fakeDashboard(t, c.routes)
			dir := t.TempDir()
			if err := os.MkdirAll(filepath.Join(dir, "susan"), 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(dir, "susan", "config.json"), []byte(`{"token": "`+testToken+`"}`), 0o600); err != nil {
				t.Fatal(err)
			}
			t.Setenv("SUSAN_ENDPOINT", d.url)
			t.Setenv("SUSAN_TOKEN", "")
			deps.Open = func() (Session, error) {
				dashboard, err := open(func() (string, error) { return dir, nil })
				return Session{Dashboard: dashboard, Endpoint: d.url}, err
			}
			Execute(context.Background(), c.args, deps)
			if strings.HasPrefix(c.name, "201") && (len(d.seen()) != 1 || d.seen()[0].path != "/api/runs") {
				t.Errorf("the dashboard received %+v, want one POST /api/runs with the token of the file", d.seen())
			}
			for name, text := range map[string]string{"stdout": out.String(), "stderr": errOut.String(), "journal": journal.String()} {
				for _, secret := range []string{value, testToken} {
					if strings.Contains(text, secret) {
						t.Errorf("%v: %s shows a secret: %q", c.args, name, text)
					}
				}
			}
		})
	}
}

// Scenario "Valeurs des entrées", for the token that solo login reads: neither output, text or JSON, shows it, whether
// the login succeeds or fails.
func TestSoloLoginNeverShowsTheToken(t *testing.T) {
	for _, c := range []struct {
		name string
		args []string
	}{
		{"text", []string{"solo", "login"}},
		{"json", []string{"solo", "login", "--output", "json"}},
		{"insecure endpoint, text", []string{"solo", "login", "--endpoint", "http://example.test"}},
		{"insecure endpoint, json", []string{"solo", "login", "--endpoint", "http://example.test", "--output", "json"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			r := runSolo(t, []byte(testToken+"\n"), nil, nil, c.args...)
			for name, text := range map[string]string{"stdout": r.out, "stderr": r.errOut} {
				if strings.Contains(text, testToken) {
					t.Errorf("%v: %s shows the token: %q", c.args, name, text)
				}
			}
		})
	}
}
