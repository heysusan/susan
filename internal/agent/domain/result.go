// Package domain porte le vocabulaire de nexus-agent : le résultat d'un run, les événements d'étape lus dans le fichier d'état et les demandes.
package domain

// Result est la fin de `awf run` : son code de sortie, ou le signal qui l'a tué (ExitCode vaut alors -1).
// Cancelled est vrai quand l'arrêt répond à une demande d'annulation du plan de contrôle. Push est le compte rendu du push de
// la branche du clone, nil pour un run sans dépôt.
type Result struct {
	ExitCode  int
	Signal    string
	Cancelled bool
	Push      *Push
}

// Succeeded dit si le run s'est terminé normalement avec le code 0.
func (r Result) Succeeded() bool { return r.Signal == "" && r.ExitCode == 0 && !r.Cancelled }

// PushStatus dit ce que l'espace de travail a fait de la branche courante du clone.
type PushStatus string

const (
	PushPushed        PushStatus = "pushed"
	PushUnchanged     PushStatus = "unchanged"
	PushDefaultBranch PushStatus = "default_branch"
	PushDetached      PushStatus = "detached"
	PushRejected      PushStatus = "rejected"
	PushFailed        PushStatus = "failed"
)

// Push est le compte rendu du push : la branche et le commit, et la fin de la sortie de git, sans le jeton de la forge.
type Push struct {
	Status         PushStatus
	Branch, Commit string
	Message        string
}
