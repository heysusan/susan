// Package awfexec lance `awf run` comme processus fils et rend son résultat.
package awfexec

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/gplanchat/susan/internal/agent/domain"
)

// Input est une entrée du workflow. Sa valeur n'est jamais journalisée.
type Input struct{ Name, Value string }

// Spec décrit le run : le workflow (nom de pack compris) et ses entrées, dans l'ordre.
type Spec struct {
	Workflow string
	Inputs   []Input
	Dir      string // dossier de travail d'awf (le projet monté dans le pod)
	// ResumeRun et ResumeFrom font lancer `awf resume <ResumeRun> --from <ResumeFrom>` au lieu de `awf run` : le fichier d'état du
	// run suspendu a été restauré avant. Awf ne charge pas les plugins à la reprise, l'agent relaie alors tous les événements.
	ResumeRun  string
	ResumeFrom string
}

// StartError signale qu'awf n'a pas pu démarrer ; la cause est chaînée.
type StartError struct{ cause error }

func (e *StartError) Error() string { return "awf n'a pas pu démarrer" }
func (e *StartError) Unwrap() error { return e.cause }

// Process est un `awf run` en cours.
type Process struct {
	cmd *exec.Cmd
}

// Start démarre `binary run <workflow> --input nom=valeur...`, ou `binary resume <run> --from <étape> --input nom=valeur...`. Le processus hérite de l'environnement de l'agent.
func Start(ctx context.Context, binary string, spec Spec) (*Process, error) {
	args := []string{"run", spec.Workflow}
	if spec.ResumeRun != "" {
		args = []string{"resume", spec.ResumeRun, "--from", spec.ResumeFrom}
	}
	for _, in := range spec.Inputs {
		args = append(args, "--input", in.Name+"="+in.Value)
	}
	cmd := exec.CommandContext(ctx, binary, args...) // #nosec G204 -- binaire et arguments viennent de la configuration de l'agent
	cmd.Dir = spec.Dir
	if spec.ResumeRun != "" {
		if path := packWorkflows(spec.Dir, spec.Workflow); path != "" {
			cmd.Env = append(os.Environ(), "AWF_WORKFLOWS_PATH="+path)
		}
	}
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	// Groupe de processus propre : l'arrêt atteint awf et tout ce qu'il a lancé.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := cmd.Start(); err != nil {
		return nil, &StartError{cause: err}
	}
	return &Process{cmd: cmd}, nil
}

// packWorkflows est le dossier des workflows du pack d'un workflow `<pack>/<nom>`, celui du projet avant le global comme pour
// `awf run` ; vide pour un workflow hors pack ou un pack introuvable. awf 0.11.9 reprend un workflow de pack sous son nom
// sans préfixe et ne le trouve que par AWF_WORKFLOWS_PATH, un dossier qu'il cherche avant .awf/workflows et
// $XDG_CONFIG_HOME/awf/workflows : posé pour un autre workflow, il pourrait masquer ceux du pack factory.
func packWorkflows(dir, workflow string) string {
	pack, _, ok := strings.Cut(workflow, "/")
	if !ok || pack == "" {
		return ""
	}
	candidates := []string{filepath.Join(dir, ".awf", "workflow-packs", pack, "workflows")}
	if data := os.Getenv("XDG_DATA_HOME"); data != "" { // ponytail: l'image le fixe toujours ; sans lui, pas de repli sur le dossier par défaut d'awf
		candidates = append(candidates, filepath.Join(data, "awf", "workflow-packs", pack, "workflows"))
	}
	for _, c := range candidates {
		if info, err := os.Stat(c); err == nil && info.IsDir() {
			return c
		}
	}
	return ""
}

// Terminate demande l'arrêt d'awf et de ses fils par SIGTERM, puis l'impose par SIGKILL après grace.
func (p *Process) Terminate(grace time.Duration) {
	pgid := p.cmd.Process.Pid // Setpgid : le groupe porte le PID du processus
	// ESRCH : le groupe a déjà disparu, il n'y a rien à arrêter.
	if err := syscall.Kill(-pgid, syscall.SIGTERM); errors.Is(err, syscall.ESRCH) {
		return
	}
	_ = syscall.Kill(-pgid, syscall.SIGCONT) // un groupe en pause ne reçoit SIGTERM qu'une fois relancé
	time.Sleep(grace)
	_ = syscall.Kill(-pgid, syscall.SIGKILL) // sans effet si le groupe est déjà parti
}

// SignalError signale qu'un signal n'a pas pu être envoyé au groupe de processus d'awf ; la cause est chaînée.
type SignalError struct{ cause error }

func (e *SignalError) Error() string { return "le signal n'a pas pu être envoyé à awf" }
func (e *SignalError) Unwrap() error { return e.cause }

// Suspend fige awf et tout ce qu'il a lancé, par SIGSTOP au groupe de processus : c'est le seul levier qui ne dépend
// pas d'awf.
func (p *Process) Suspend() error { return p.signal(syscall.SIGSTOP) }

// Continue relance le groupe figé par Suspend.
func (p *Process) Continue() error { return p.signal(syscall.SIGCONT) }

func (p *Process) signal(sig syscall.Signal) error {
	if err := syscall.Kill(-p.cmd.Process.Pid, sig); err != nil {
		return &SignalError{cause: err}
	}
	return nil
}

// Wait attend la fin du processus. Un code non nul ou un signal est un résultat, pas une erreur : c'est ce que l'agent rapporte.
func (p *Process) Wait() domain.Result {
	err := p.cmd.Wait()
	if err == nil {
		return domain.Result{}
	}
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		if status, ok := exit.Sys().(syscall.WaitStatus); ok && status.Signaled() {
			return domain.Result{ExitCode: -1, Signal: signalName(status.Signal())}
		}
		return domain.Result{ExitCode: exit.ExitCode()}
	}
	// Échec d'attente hors sortie du processus (descripteurs) : le run n'a pas de code fiable.
	return domain.Result{ExitCode: -1}
}

func signalName(s syscall.Signal) string {
	switch s {
	case syscall.SIGKILL:
		return "SIGKILL"
	case syscall.SIGTERM:
		return "SIGTERM"
	case syscall.SIGINT:
		return "SIGINT"
	case syscall.SIGSEGV:
		return "SIGSEGV"
	default:
		return s.String()
	}
}
