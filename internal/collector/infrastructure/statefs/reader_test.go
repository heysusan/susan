package statefs_test

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/gplanchat/susan/internal/collector/infrastructure/statefs"
)

func TestTheReaderReadsOnlyUnderItsRoots(t *testing.T) {
	states, elsewhere := t.TempDir(), t.TempDir()
	inside, secret := filepath.Join(states, "run.json"), filepath.Join(elsewhere, "tls.key")
	for path, content := range map[string]string{inside: "state", secret: "key"} {
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	link := filepath.Join(states, "link.json")
	if err := os.Symlink(secret, link); err != nil {
		t.Fatal(err)
	}
	reader := statefs.Reader{Roots: []string{filepath.Join(elsewhere, "absent"), states}}

	if content, err := reader.Read(inside); err != nil || string(content) != "state" {
		t.Fatalf("fichier du dossier permis : %q, %v", content, err)
	}
	var outside *statefs.OutsideRoots
	for name, path := range map[string]string{"hors du dossier": secret, "lien vers l'extérieur": link, "remontée": filepath.Join(states, "..", filepath.Base(elsewhere), "tls.key"), "le dossier lui-même": states} {
		if content, err := reader.Read(path); !errors.As(err, &outside) || content != nil {
			t.Errorf("%s : %q, %v", name, content, err)
		}
	}
	var unreadable *statefs.Unreadable
	if _, err := reader.Read(filepath.Join(states, "absent.json")); !errors.As(err, &unreadable) {
		t.Errorf("fichier absent : %v", err)
	}
}
