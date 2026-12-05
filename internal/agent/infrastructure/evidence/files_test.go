package evidence_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gplanchat/susan/internal/agent/infrastructure/evidence"
)

func write(t *testing.T, path, content string, mtime time.Time) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(path, mtime, mtime); err != nil {
		t.Fatal(err)
	}
}

// Lignes réelles d'une session de Claude Code 2.1.325 refusée par l'API (clé factice), réduites aux champs lus.
const session = `{"type":"user","message":{"role":"user","content":"Rédigez le change, consigne complète du workflow"}}
{"type":"assistant","isApiErrorMessage":true,"error":"authentication_failed","message":{"role":"assistant","model":"<synthetic>","content":[{"type":"text","text":"Invalid API key · Fix external API key"}]}}
`

// La preuve d'un run en échec : le dernier message d'erreur de l'API dans la session la plus récente de Claude Code, puis
// chaque rapport .awf/status/*.json sur une ligne. Ni la consigne envoyée au modèle, ni une autre session.
func TestTheEvidenceHoldsTheModelErrorAndTheReportsOfAwf(t *testing.T) {
	work, claude := t.TempDir(), t.TempDir()
	old := time.Now().Add(-time.Hour)
	write(t, filepath.Join(claude, "projects", "-workspace", "ancienne.jsonl"), `{"type":"assistant","message":{"role":"assistant","content":[{"type":"text","text":"session précédente"}]}}`+"\n", old)
	write(t, filepath.Join(claude, "projects", "-workspace", "recente.jsonl"), session, time.Now())
	write(t, filepath.Join(work, ".awf", "status", "flow-propose.json"), "{\n  \"phase\": \"agent\",\n  \"status\": \"failed\"\n}\n", time.Now())
	write(t, filepath.Join(work, ".awf", "status", "flow-propose.attempts"), "attempt\n", time.Now())

	got := evidence.Files{WorkDir: work, ClaudeDir: claude}.Collect()

	want := "claude: authentication_failed: Invalid API key · Fix external API key\n" +
		`.awf/status/flow-propose.json: {"phase":"agent","status":"failed"}` + "\n"
	if got != want {
		t.Fatalf("Collect =\n%s\nattendu\n%s", got, want)
	}
	if strings.Contains(got, "consigne") || strings.Contains(got, "précédente") {
		t.Errorf("la preuve porte la consigne ou une autre session : %q", got)
	}
}

// Sans erreur de l'API, le dernier texte du modèle ; sans session ni rapport, rien.
func TestWithoutAnAPIErrorTheLastTextOfTheModelAndOtherwiseNothing(t *testing.T) {
	work, claude := t.TempDir(), t.TempDir()
	if got := (evidence.Files{WorkDir: work, ClaudeDir: claude}).Collect(); got != "" {
		t.Fatalf("Collect sans rien = %q", got)
	}
	write(t, filepath.Join(claude, "projects", "p", "s.jsonl"),
		`{"type":"assistant","message":{"role":"assistant","content":[{"type":"text","text":"premier"}]}}`+"\n"+
			`{"type":"assistant","message":{"role":"assistant","content":[{"type":"tool_use","name":"Read"},{"type":"text","text":"dernier"}]}}`+"\n"+
			"ligne illisible\n", time.Now())
	if got := (evidence.Files{WorkDir: work, ClaudeDir: claude}).Collect(); got != "claude: dernier\n" {
		t.Fatalf("Collect = %q", got)
	}
}
