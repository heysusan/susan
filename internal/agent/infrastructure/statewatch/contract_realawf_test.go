//go:build realawf

package statewatch_test

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gplanchat/susan/internal/agent/domain"
	"github.com/gplanchat/susan/internal/agent/infrastructure/statewatch"
)

// Test de contrat avec un vrai awf, à lancer à chaque version d'AWF (constat 11) :
//
//	AWF_BIN=<binaire awf> go test -tags realawf -run RealAwf ./internal/agent/infrastructure/statewatch
//
// Il vérifie ce sur quoi repose le rattrapage : le fichier d'état d'awf contient chaque étape terminée, avec ou sans plugin,
// et celui d'une reprise (qui ne charge pas les plugins) se relit en entier. Une reprise ne part que d'une étape déjà exécutée
// (`--from use` échoue : « step not found in execution history ») : l'étape de reprise d'une demande est l'étape de décision.

const askWorkflow = `name: ask
version: "1.0.0"
inputs:
  - name: reponse
    type: string
    default: "none"
states:
  initial: first
  first: {type: step, command: "echo first", on_success: check, on_failure: err}
  check: {type: step, command: "test '{{.inputs.reponse}}' != 'none'", on_success: use, on_failure: pause}
  pause: {type: step, command: "exit 75", on_success: use, on_failure: waiting}
  use: {type: step, command: "echo ANSWER={{.inputs.reponse}}", on_success: done, on_failure: err}
  done: {type: terminal, status: success}
  waiting: {type: terminal, status: failure}
  err: {type: terminal, status: failure}
`

type awfEnv struct {
	t      *testing.T
	bin    string
	dir    string
	states string
}

func newAwfEnv(t *testing.T) *awfEnv {
	t.Helper()
	bin := os.Getenv("AWF_BIN")
	if bin == "" {
		t.Skip("AWF_BIN n'est pas défini")
	}
	root := t.TempDir()
	e := &awfEnv{t: t, bin: bin, dir: filepath.Join(root, "proj"), states: filepath.Join(root, "share", "awf", "states")}
	if err := os.MkdirAll(filepath.Join(e.dir, ".awf", "workflows"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(e.dir, ".awf", "workflows", "ask.yaml"), []byte(askWorkflow), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(root, "conf"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("XDG_DATA_HOME", filepath.Join(root, "share"))
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(root, "conf"))
	t.Setenv("AWF_PLUGINS_PATH", filepath.Join(root, "no-plugins")) // aucun plugin : tout vient du fichier d'état
	return e
}

func (e *awfEnv) awf(args ...string) (string, int) {
	e.t.Helper()
	cmd := exec.Command(e.bin, args...)
	cmd.Dir = e.dir
	out, err := cmd.CombinedOutput()
	code := 0
	if exit, ok := err.(*exec.ExitError); ok {
		code = exit.ExitCode()
	} else if err != nil {
		e.t.Fatalf("awf %v : %v", args, err)
	}
	return string(out), code
}

// events lit le dossier d'état comme le fait l'agent, avec une mémoire neuve, et rend tout ce qu'il y trouve.
func (e *awfEnv) events() []domain.StepEvent {
	e.t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 600*time.Millisecond)
	defer cancel()
	var got []domain.StepEvent
	for ev := range statewatch.Watch(ctx, e.states, 20*time.Millisecond) {
		got = append(got, ev)
	}
	return got
}

func completed(events []domain.StepEvent) map[string]domain.StepStatus {
	out := map[string]domain.StepStatus{}
	for _, ev := range events {
		if ev.Status != domain.StepRunning {
			out[ev.Step] = ev.Status
		}
	}
	return out
}

func TestRealAwfStateFileHoldsEveryStepEvenWhenThePluginSawNothing(t *testing.T) {
	e := newAwfEnv(t)
	out, code := e.awf("run", "ask")
	if code != 3 {
		t.Fatalf("awf run : code %d\n%s", code, out)
	}

	got := completed(e.events())

	for step, want := range map[string]domain.StepStatus{"first": domain.StepCompleted, "check": domain.StepFailed, "pause": domain.StepFailed} {
		if got[step] != want {
			t.Errorf("étape %s : %q au lieu de %q (événements : %v)", step, got[step], want, got)
		}
	}
}

func TestRealAwfResumeWithoutPluginIsFollowedFromItsStateFileAlone(t *testing.T) {
	e := newAwfEnv(t)
	if out, code := e.awf("run", "ask"); code != 3 {
		t.Fatalf("awf run : code %d\n%s", code, out)
	}
	files, _ := filepath.Glob(filepath.Join(e.states, "*.json"))
	if len(files) != 1 {
		t.Fatalf("fichiers d'état : %v", files)
	}
	id := strings.TrimSuffix(filepath.Base(files[0]), ".json")

	if out, code := e.awf("resume", id, "--from", "check", "--input", "reponse=A"); code != 0 {
		t.Fatalf("awf resume : code %d\n%s", code, out)
	}

	events := e.events()
	got := completed(events)
	if got["use"] != domain.StepCompleted || got["first"] != domain.StepCompleted {
		t.Errorf("après la reprise : %v", got)
	}
	for i, ev := range events {
		if ev.Seq != uint64(i+1) {
			t.Fatalf("numérotation rompue : %+v", events)
		}
	}
}

func TestRealAwfStateFileOfASuspendedRunIsCapturedByteForByte(t *testing.T) {
	e := newAwfEnv(t)
	if out, code := e.awf("run", "ask"); code != 3 {
		t.Fatalf("awf run : code %d\n%s", code, out)
	}
	files, _ := filepath.Glob(filepath.Join(e.states, "*.json"))
	if len(files) != 1 {
		t.Fatalf("fichiers d'état : %v", files)
	}
	onDisk, err := os.ReadFile(files[0])
	if err != nil {
		t.Fatal(err)
	}

	state, suspended, err := statewatch.Suspension{Dir: e.states, Step: "waiting"}.Capture()

	if err != nil || !suspended || string(state) != string(onDisk) {
		t.Fatalf("capture : %d octets, suspendu %v, %v", len(state), suspended, err)
	}
	if _, suspended, _ := (statewatch.Suspension{Dir: e.states, Step: "err"}).Capture(); suspended {
		t.Error("un run arrêté sur waiting est dit arrêté sur err")
	}
}

func TestRealAwfResumesFromAStateFileRestoredInAnEmptyPod(t *testing.T) {
	e := newAwfEnv(t)
	if out, code := e.awf("run", "ask"); code != 3 {
		t.Fatalf("awf run : code %d\n%s", code, out)
	}
	state, suspended, err := statewatch.Suspension{Dir: e.states, Step: "waiting"}.Capture()
	if err != nil || !suspended {
		t.Fatalf("capture : %v, %v", suspended, err)
	}

	fresh := t.TempDir() // a pod that has never seen the run
	t.Setenv("XDG_DATA_HOME", fresh)
	id, err := statewatch.Restore(filepath.Join(fresh, "awf", "states"), state)
	if err != nil {
		t.Fatal(err)
	}

	out, code := e.awf("resume", id, "--from", "check", "--input", "reponse=A")

	if code != 0 {
		t.Fatalf("awf resume : code %d\n%s", code, out)
	}
	after, err := os.ReadFile(filepath.Join(fresh, "awf", "states", id+".json"))
	if err != nil || !strings.Contains(string(after), "ANSWER=A") || !strings.Contains(string(after), `"completed"`) {
		t.Fatalf("le fichier repris ne montre pas la réponse : %v\n%s", err, after)
	}
}
