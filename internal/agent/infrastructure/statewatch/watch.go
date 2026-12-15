// Package statewatch lit les fichiers d'état qu'AWF écrit dans le dossier du pod et en tire des événements d'étape.
package statewatch

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sort"
	"time"

	"github.com/gplanchat/susan/internal/agent/application"
	"github.com/gplanchat/susan/internal/agent/domain"
)

// file reprend ce que l'agent lit d'un fichier d'état. La sortie d'une étape est lue pour y chercher une demande
// (domain.ParseRequest) et, pour une étape en échec, pour en remettre la fin bornée et masquée ; ni l'environnement ni les
// entrées des étapes ne sont lus.
type file struct {
	WorkflowID   string
	WorkflowName string
	ParentRunID  string
	Status       string
	CurrentStep  string
	StartedAt    time.Time
	States       map[string]stepFile
}

type stepFile struct {
	Name                                  string
	Status                                string
	StartedAt, CompletedAt                time.Time
	TokensUsed, TokensInput, TokensOutput uint64
	Model                                 string
	Output, Stderr                        string
	OutputPath, StderrPath                string // AWF y écrit une sortie trop longue pour le fichier d'état
}

// outputTail is how much of a file of output the agent reads: far more than it sends, which is the end of it.
const outputTail = 64 << 10

// tailOf reads the end of a file of output that AWF names. A file that cannot be read gives nothing: the output in the state
// file stands alone.
func tailOf(path string) string {
	f, err := os.Open(path) // #nosec G304 -- fichier de sortie qu'AWF nomme dans le dossier du pod
	if err != nil {
		return ""
	}
	defer f.Close() //nolint:errcheck // lecture seule
	info, err := f.Stat()
	if err != nil {
		return ""
	}
	buf := make([]byte, min(info.Size(), outputTail))
	n, _ := f.ReadAt(buf, info.Size()-int64(len(buf))) // une lecture courte rend ce qu'elle a lu
	return string(buf[:n])
}

// Watch sonde dir à chaque intervalle et rend les événements d'étape, numérotés à partir de 1. Le flux se ferme avec ctx.
// ponytail: sondage plutôt qu'inotify, un intervalle de 500 ms suffit pour un état écrit à chaque étape.
func Watch(ctx context.Context, dir string, every time.Duration) <-chan domain.StepEvent {
	out := make(chan domain.StepEvent)
	go func() {
		defer close(out)
		memory := domain.NewMemory()
		var seq uint64
		tick := time.NewTicker(every)
		defer tick.Stop()
		for {
			for _, snap := range snapshots(dir) {
				for _, e := range domain.Diff(memory, snap) {
					seq++
					e.Seq = seq
					select {
					case out <- e:
					case <-ctx.Done():
						return
					}
				}
			}
			select {
			case <-tick.C:
			case <-ctx.Done():
				return
			}
		}
	}()
	return out
}

// snapshots lit les fichiers *.json de dir, du plus ancien au plus récent. Un fichier illisible (disparu, tronqué)
// est laissé de côté : AWF le réécrit en entier, et le tour suivant le relit.
func snapshots(dir string) []domain.Snapshot {
	paths, err := filepath.Glob(filepath.Join(dir, "*.json"))
	if err != nil {
		return nil
	}
	var snaps []domain.Snapshot
	for _, path := range paths {
		raw, err := os.ReadFile(path) // #nosec G304 -- dossier d'état de l'agent
		if err != nil {
			continue // retenté au tour suivant
		}
		var f file
		if err := json.Unmarshal(raw, &f); err != nil {
			continue // fichier en cours d'écriture : retenté au tour suivant
		}
		snaps = append(snaps, translate(f))
	}
	sort.SliceStable(snaps, func(i, j int) bool { return snaps[i].StartedAt.Before(snaps[j].StartedAt) })
	return snaps
}

func translate(f file) domain.Snapshot {
	steps := make([]domain.Step, 0, len(f.States))
	for name, s := range f.States {
		if s.Name != "" {
			name = s.Name
		}
		step := domain.Step{
			Name: name, Status: domain.StepStatus(s.Status), StartedAt: s.StartedAt, CompletedAt: s.CompletedAt,
			TokensUsed: s.TokensUsed, TokensInput: s.TokensInput, TokensOutput: s.TokensOutput, Model: s.Model, Output: s.Output,
		}
		if step.Status == domain.StepFailed {
			step.Stderr = s.Stderr
			if s.OutputPath != "" {
				step.Output += tailOf(s.OutputPath)
			}
			if s.StderrPath != "" {
				step.Stderr += tailOf(s.StderrPath)
			}
		}
		steps = append(steps, step)
	}
	// AWF garde les étapes dans une table : l'ordre d'exécution est celui des débuts.
	sort.Slice(steps, func(i, j int) bool {
		if !steps[i].StartedAt.Equal(steps[j].StartedAt) {
			return steps[i].StartedAt.Before(steps[j].StartedAt)
		}
		return steps[i].Name < steps[j].Name
	})
	return domain.Snapshot{
		Key: f.WorkflowID, Workflow: f.WorkflowName, Child: f.ParentRunID != "", Parent: f.ParentRunID,
		Running: f.Status == "running", Current: f.CurrentStep, StartedAt: f.StartedAt, Steps: steps,
	}
}

// Suspension lit le fichier d'état d'un run qu'une demande a suspendu : celui des fichiers de dir sans run parent qui a été
// écrit en dernier. Le run est suspendu quand son état courant est Step, l'état terminal que la convention des demandes réserve
// à « la demande est postée, le run attend la réponse ». Le fichier est rendu tel quel, octet pour octet.
type Suspension struct{ Dir, Step string }

var _ application.Suspension = Suspension{}

func (s Suspension) Capture() (state application.StateFile, suspended bool, err error) {
	paths, err := filepath.Glob(filepath.Join(s.Dir, "*.json"))
	if err != nil {
		return application.StateFile{}, false, &ReadError{Dir: s.Dir, Err: err}
	}
	var (
		newest  time.Time
		content []byte
		current string
		chosen  application.StateFile
	)
	for _, path := range paths {
		info, err := os.Stat(path)
		if err != nil {
			return application.StateFile{}, false, &ReadError{Dir: s.Dir, Err: err}
		}
		raw, err := os.ReadFile(path) // #nosec G304 -- dossier d'état de l'agent
		if err != nil {
			return application.StateFile{}, false, &ReadError{Dir: s.Dir, Err: err}
		}
		var f file
		if err := json.Unmarshal(raw, &f); err != nil {
			return application.StateFile{}, false, &ReadError{Dir: s.Dir, Err: err}
		}
		if f.ParentRunID != "" || !info.ModTime().After(newest) {
			continue
		}
		newest, content, current = info.ModTime(), raw, f.CurrentStep
		chosen = application.StateFile{ExecutionID: f.WorkflowID, Path: path, Content: raw}
	}
	if content == nil || current != s.Step {
		return application.StateFile{}, false, nil
	}
	return chosen, true, nil
}

// Store restaure dans Dir le fichier d'état d'un run à reprendre.
type Store struct{ Dir string }

var _ application.StateStore = Store{}

func (s Store) Restore(state []byte) (string, error) { return Restore(s.Dir, state) }

// AnswerInput gives the input that the request line of the last finished step of a state file names.
// The steps decode into a map, which loses the order of the file: the last finished step is the one with the latest
// CompletedAt, ties broken by the greatest name. No finished step or no request line gives an empty name.
func (s Store) AnswerInput(state []byte) (string, error) {
	var f file
	if err := json.Unmarshal(state, &f); err != nil {
		return "", &ReadError{Dir: s.Dir, Err: err}
	}
	var last *stepFile
	var lastName string
	for name, step := range f.States {
		if step.Status != string(domain.StepCompleted) && step.Status != string(domain.StepFailed) {
			continue
		}
		if last == nil || step.CompletedAt.After(last.CompletedAt) || (step.CompletedAt.Equal(last.CompletedAt) && name > lastName) {
			last, lastName = &step, name
		}
	}
	if last == nil {
		return "", nil
	}
	output := last.Output
	if output == "" && last.OutputPath != "" {
		output = tailOf(last.OutputPath)
	}
	r, err := domain.ParseRequest(output)
	if err != nil {
		return "", &ReadError{Dir: s.Dir, Err: err}
	}
	if r == nil {
		return "", nil
	}
	return r.Input, nil
}

// ReadError signale un fichier d'état que l'agent n'a pas pu lire ; la cause est chaînée.
type ReadError struct {
	Dir string
	Err error
}

func (*ReadError) Error() string {
	return "Le fichier d'état du run n'a pas pu être lu : voir la cause."
}
func (e *ReadError) Unwrap() error { return e.Err }

// Restore écrit dans dir le fichier d'état d'un run suspendu, sous le nom <identifiant d'exécution>.json, et rend cet
// identifiant, lu dans le fichier. L'écriture passe par un fichier temporaire puis un renommage, comme celle d'AWF.
func Restore(dir string, state []byte) (execution string, err error) {
	var f file
	if err := json.Unmarshal(state, &f); err != nil {
		return "", &ReadError{Dir: dir, Err: err}
	}
	if f.WorkflowID == "" {
		return "", &ReadError{Dir: dir, Err: errNoExecutionID}
	}
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return "", &ReadError{Dir: dir, Err: err}
	}
	tmp, err := os.CreateTemp(dir, ".restore-*")
	if err != nil {
		return "", &ReadError{Dir: dir, Err: err}
	}
	defer os.Remove(tmp.Name()) //nolint:errcheck // absent après le renommage
	if _, err := tmp.Write(state); err != nil {
		tmp.Close() //nolint:errcheck // l'écriture a déjà échoué
		return "", &ReadError{Dir: dir, Err: err}
	}
	if err := tmp.Close(); err != nil {
		return "", &ReadError{Dir: dir, Err: err}
	}
	if err := os.Rename(tmp.Name(), filepath.Join(dir, f.WorkflowID+".json")); err != nil {
		return "", &ReadError{Dir: dir, Err: err}
	}
	return f.WorkflowID, nil
}

var errNoExecutionID = errors.New("le fichier d'état ne porte pas d'identifiant d'exécution")
