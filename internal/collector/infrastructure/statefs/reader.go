// Package statefs lit le fichier d'état d'un run au moment de son envoi à l'opérateur. Le chemin vient d'un émetteur du
// pod : le lecteur ne sort pas des dossiers qui lui sont donnés, pour qu'un message de la socket ne fasse pas partir un
// autre fichier du sidecar, comme sa clé TLS.
package statefs

import (
	"os"
	"path/filepath"
	"strings"
)

// OutsideRoots signale un chemin qui ne mène dans aucun des dossiers permis, lien symbolique résolu.
type OutsideRoots struct{ Path string }

func (e *OutsideRoots) Error() string {
	return "le fichier d'état demandé est hors des dossiers que le collecteur peut lire"
}

// Unreadable signale un fichier d'état absent ou illisible ; la cause est chaînée.
type Unreadable struct{ Cause error }

func (e *Unreadable) Error() string { return "le fichier d'état n'a pas pu être lu" }
func (e *Unreadable) Unwrap() error { return e.Cause }

// Reader lit les fichiers des dossiers Roots.
type Reader struct{ Roots []string }

func (r Reader) Read(path string) ([]byte, error) {
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil {
		return nil, &Unreadable{Cause: err}
	}
	for _, root := range r.Roots {
		base, err := filepath.EvalSymlinks(root)
		if err != nil {
			continue // un dossier absent ne permet rien
		}
		if strings.HasPrefix(resolved, base+string(filepath.Separator)) {
			content, err := os.ReadFile(resolved) // #nosec G304 -- chemin contrôlé : sous un dossier permis, liens résolus
			if err != nil {
				return nil, &Unreadable{Cause: err}
			}
			return content, nil
		}
	}
	return nil, &OutsideRoots{Path: path}
}
