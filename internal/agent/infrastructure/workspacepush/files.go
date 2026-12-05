// Package workspacepush demande le push de la branche du clone à l'espace de travail du run, par deux fichiers du dossier
// .git du clone que l'espace de travail partage avec l'agent : l'agent écrit la demande, l'espace de travail le compte rendu.
// Les noms suivent internal/workspace (PushRequestFile, PushResultFile), que l'agent n'importe pas.
package workspacepush

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/gplanchat/susan/internal/agent/application"
	"github.com/gplanchat/susan/internal/agent/domain"
)

const (
	requestFile = "nexus-push-request"
	resultFile  = "nexus-push-result"
)

// Files demande le push dans Dir, puis attend le compte rendu au plus Wait, en le cherchant toutes les Every.
type Files struct {
	Dir         string
	Wait, Every time.Duration
}

var _ application.Pusher = Files{}

// Push efface un compte rendu laissé par le workflow, écrit la demande et lit le compte rendu. Un fichier qui ne s'écrit
// pas, un espace de travail qui ne répond pas dans le délai ou un statut inconnu donnent un push PushFailed qui le dit.
func (f Files) Push(ctx context.Context) domain.Push {
	result := filepath.Join(f.Dir, resultFile)
	if err := os.Remove(result); err != nil && !os.IsNotExist(err) {
		return domain.Push{Status: domain.PushFailed, Message: "The agent could not clear the report of the push: " + err.Error()}
	}
	if err := os.WriteFile(filepath.Join(f.Dir, requestFile), nil, 0o644); err != nil { // #nosec G306 -- l'espace de travail, autre utilisateur, le lit
		return domain.Push{Status: domain.PushFailed, Message: "The agent could not ask the workspace for the push: " + err.Error()}
	}
	deadline := time.Now().Add(f.Wait)
	for {
		if raw, err := os.ReadFile(result); err == nil { // #nosec G304 -- fichier du clone que l'espace de travail écrit
			return parse(string(raw))
		}
		if time.Now().After(deadline) {
			return domain.Push{Status: domain.PushFailed, Message: "The workspace did not report the push within " + f.Wait.String() + "."}
		}
		select {
		case <-ctx.Done():
			return domain.Push{Status: domain.PushFailed, Message: "The agent stopped before the workspace reported the push."}
		case <-time.After(f.Every):
		}
	}
}

func parse(raw string) domain.Push {
	var p domain.Push
	for _, line := range strings.Split(raw, "\n") {
		key, value, _ := strings.Cut(line, "=")
		switch key {
		case "status":
			p.Status = domain.PushStatus(value)
		case "branch":
			p.Branch = value
		case "commit":
			p.Commit = value
		case "message":
			p.Message = strings.TrimSpace(value)
		}
	}
	switch p.Status {
	case domain.PushPushed, domain.PushUnchanged, domain.PushDefaultBranch, domain.PushDetached, domain.PushRejected, domain.PushFailed:
	default:
		p.Status = domain.PushFailed
	}
	return p
}
