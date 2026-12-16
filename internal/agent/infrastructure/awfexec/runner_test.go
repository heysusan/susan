package awfexec_test

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/gplanchat/susan/internal/agent/domain"
	"github.com/gplanchat/susan/internal/agent/infrastructure/awfexec"
)

// fakeAwf écrit un script qui joue le rôle d'`awf` : il note ses arguments puis exécute body.
func fakeAwf(t *testing.T, body string) (binary, argsFile string) {
	t.Helper()
	dir := t.TempDir()
	argsFile = filepath.Join(dir, "args")
	binary = filepath.Join(dir, "awf")
	script := "#!/usr/bin/env bash\nprintf '%s\\n' \"$@\" > " + argsFile + "\n" + body + "\n"
	if err := os.WriteFile(binary, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return binary, argsFile
}

func run(t *testing.T, binary string, spec awfexec.Spec) domain.Result {
	t.Helper()
	process, err := awfexec.Start(context.Background(), binary, spec)
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	return process.Wait()
}

func TestSuccessCarriesExitCodeZero(t *testing.T) {
	binary, _ := fakeAwf(t, "exit 0")

	result := run(t, binary, awfexec.Spec{Workflow: "demo"})

	if !result.Succeeded() || result.ExitCode != 0 {
		t.Fatalf("attendu un succès, reçu %+v", result)
	}
}

func TestFailureKeepsTheExitCode(t *testing.T) {
	binary, _ := fakeAwf(t, "exit 30")

	result := run(t, binary, awfexec.Spec{Workflow: "demo"})

	if result.Succeeded() || result.ExitCode != 30 || result.Signal != "" {
		t.Fatalf("attendu le code 30 sans signal, reçu %+v", result)
	}
}

func TestDeathBySignalNamesTheSignal(t *testing.T) {
	binary, _ := fakeAwf(t, "kill -KILL $$")

	result := run(t, binary, awfexec.Spec{Workflow: "demo"})

	if result.Succeeded() || result.Signal != "SIGKILL" || result.ExitCode != -1 {
		t.Fatalf("attendu SIGKILL et le code -1, reçu %+v", result)
	}
}

func TestWorkflowAndInputsReachAwfInOrder(t *testing.T) {
	binary, argsFile := fakeAwf(t, "exit 0")

	run(t, binary, awfexec.Spec{Workflow: "factory/apply-change", Inputs: []awfexec.Input{{Name: "change", Value: "alpha"}, {Name: "max_tasks", Value: "2"}}})

	raw, err := os.ReadFile(argsFile)
	if err != nil {
		t.Fatal(err)
	}
	got := strings.Fields(string(raw))
	want := []string{"run", "factory/apply-change", "--input", "change=alpha", "--input", "max_tasks=2"}
	if strings.Join(got, " ") != strings.Join(want, " ") {
		t.Fatalf("arguments d'awf : %v, attendu %v", got, want)
	}
}

func TestMissingBinaryIsAStartError(t *testing.T) {
	_, err := awfexec.Start(context.Background(), filepath.Join(t.TempDir(), "absent"), awfexec.Spec{Workflow: "demo"})

	var startErr *awfexec.StartError
	if !errors.As(err, &startErr) || errors.Unwrap(err) == nil {
		t.Fatalf("attendu un StartError portant sa cause, reçu %v", err)
	}
	if strings.Contains(err.Error(), "absent") {
		t.Fatal("le message d'erreur ne contient pas de donnée interpolée")
	}
}

func TestTerminateStopsAwfWithSIGTERMWhenItListens(t *testing.T) {
	binary, _ := fakeAwf(t, "sleep 30")
	process, err := awfexec.Start(context.Background(), binary, awfexec.Spec{Workflow: "demo"})
	if err != nil {
		t.Fatal(err)
	}

	start := time.Now()
	go process.Terminate(5 * time.Second)
	result := process.Wait()

	if result.Signal != "SIGTERM" || time.Since(start) > 3*time.Second {
		t.Fatalf("attendu SIGTERM rapidement, reçu %+v après %v", result, time.Since(start))
	}
}

func TestTerminateForcesTheStopAfterTheGraceDelay(t *testing.T) {
	ready := filepath.Join(t.TempDir(), "ready")
	binary, _ := fakeAwf(t, "trap '' TERM; touch "+ready+"; while true; do sleep 0.05; done")
	process, err := awfexec.Start(context.Background(), binary, awfexec.Spec{Workflow: "demo"})
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 100; i++ { // le piège doit être posé avant la demande d'arrêt
		if _, err := os.Stat(ready); err == nil {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}

	go process.Terminate(200 * time.Millisecond)
	result := process.Wait()

	if result.Signal != "SIGKILL" {
		t.Fatalf("attendu SIGKILL après le délai, reçu %+v", result)
	}
}

func TestTerminateReachesTheChildrenOfAwf(t *testing.T) {
	pidFile := filepath.Join(t.TempDir(), "child.pid")
	binary, _ := fakeAwf(t, "sleep 30 & echo $! > "+pidFile+"; wait")
	process, err := awfexec.Start(context.Background(), binary, awfexec.Spec{Workflow: "demo"})
	if err != nil {
		t.Fatal(err)
	}
	var pid int
	for i := 0; i < 100 && pid == 0; i++ {
		if raw, err := os.ReadFile(pidFile); err == nil {
			fmt.Sscanf(string(raw), "%d", &pid)
		}
		time.Sleep(20 * time.Millisecond)
	}
	if pid == 0 {
		t.Fatal("le processus fils n'a pas démarré")
	}

	go process.Terminate(time.Second)
	process.Wait()

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if !alive(pid) {
			return // le fils est mort
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("le processus fils d'awf a survécu à l'arrêt")
}

// alive dit si le processus pid tourne encore. Un zombie est mort : dans un conteneur dont le processus 1 ne récupère pas
// les orphelins (nexus-agent dans le pod d'un run), le fils tué d'awf reste zombie, et kill(pid, 0) réussit encore sur lui.
func alive(pid int) bool {
	if err := syscall.Kill(pid, 0); err != nil {
		return false
	}
	raw, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
	if err != nil {
		return true // ponytail: sans /proc (macOS), seul kill(pid, 0) répond
	}
	// L'état suit la parenthèse qui ferme le nom de la commande : « pid (nom) Z ... ».
	i := strings.LastIndexByte(string(raw), ')')
	return i < 0 || i+2 >= len(raw) || raw[i+2] != 'Z'
}

func TestAResumeRunsAwfResumeFromTheStepWithTheAnswerAsInput(t *testing.T) {
	binary, argsFile := fakeAwf(t, "exit 0")

	run(t, binary, awfexec.Spec{ResumeRun: "exec-1", ResumeFrom: "use", Inputs: []awfexec.Input{{Name: "reponse_1", Value: "A"}}})

	raw, err := os.ReadFile(argsFile)
	if err != nil {
		t.Fatal(err)
	}
	if got, want := strings.Fields(string(raw)), []string{"resume", "exec-1", "--from", "use", "--input", "reponse_1=A"}; strings.Join(got, " ") != strings.Join(want, " ") {
		t.Fatalf("arguments %v, attendu %v", got, want)
	}
}

// state rend l'état d'un processus lu dans /proc : « T » pour un processus arrêté par un signal.
func state(t *testing.T, pid string) string {
	t.Helper()
	raw, err := os.ReadFile("/proc/" + strings.TrimSpace(pid) + "/stat")
	if err != nil {
		t.Fatalf("processus %s : %v", pid, err)
	}
	fields := strings.Fields(string(raw[strings.LastIndex(string(raw), ")")+1:])) // après le nom, qui peut contenir des espaces
	return fields[0]
}

// Spec run-agent, « Journal à 90 % » et « File vidée » : awf et ses processus enfants sont figés, puis reprennent.
func TestSuspendFreezesAwfAndItsChildrenAndContinueLetsThemGoOn(t *testing.T) {
	dir := t.TempDir()
	pids, ticks := filepath.Join(dir, "pids"), filepath.Join(dir, "ticks")
	binary, _ := fakeAwf(t, "(while true; do echo x >> "+ticks+"; sleep 0.02; done) & echo $$ $! > "+pids+"; wait")
	process, err := awfexec.Start(context.Background(), binary, awfexec.Spec{Workflow: "w"})
	if err != nil {
		t.Fatal(err)
	}
	defer process.Terminate(0)
	var both []string
	for deadline := time.Now().Add(3 * time.Second); len(both) != 2 && time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		raw, _ := os.ReadFile(pids)
		both = strings.Fields(string(raw))
	}
	if len(both) != 2 {
		t.Fatal("le faux awf n'a pas démarré")
	}
	size := func() int64 {
		info, err := os.Stat(ticks)
		if err != nil {
			return 0
		}
		return info.Size()
	}

	if err := process.Suspend(); err != nil {
		t.Fatal(err)
	}
	time.Sleep(50 * time.Millisecond)
	for _, pid := range both {
		if got := state(t, pid); got != "T" {
			t.Errorf("processus %s : état %q après la pause, attendu T", pid, got)
		}
	}
	frozen := size()
	time.Sleep(100 * time.Millisecond)
	if size() != frozen {
		t.Error("un processus enfant a continué pendant la pause")
	}

	if err := process.Continue(); err != nil {
		t.Fatal(err)
	}
	for deadline := time.Now().Add(3 * time.Second); size() == frozen && time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
	}
	if size() == frozen {
		t.Error("awf n'a pas repris après la relance")
	}
}

// Une annulation pendant une pause arrête quand même awf. Le faux awf traite SIGTERM, comme le vrai : un processus figé
// ne reçoit un signal traité qu'une fois relancé.
func TestTerminateReachesASuspendedAwf(t *testing.T) {
	ready := filepath.Join(t.TempDir(), "ready")
	binary, _ := fakeAwf(t, "trap 'exit 7' TERM; touch "+ready+"; while true; do sleep 0.02; done")
	process, err := awfexec.Start(context.Background(), binary, awfexec.Spec{Workflow: "w"})
	if err != nil {
		t.Fatal(err)
	}
	for deadline := time.Now().Add(3 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		if _, err := os.Stat(ready); err == nil {
			break
		}
	}
	if err := process.Suspend(); err != nil {
		t.Fatal(err)
	}
	done := make(chan domain.Result, 1)
	go func() { done <- process.Wait() }()
	go process.Terminate(10 * time.Second)
	select {
	case result := <-done:
		if result.ExitCode != 7 || result.Signal != "" {
			t.Errorf("awf en pause : %+v, attendu sa sortie sur SIGTERM, sans attendre l'arrêt forcé", result)
		}
	case <-time.After(3 * time.Second):
		process.Terminate(0)
		t.Fatal("awf en pause n'a pas reçu l'arrêt")
	}
}

func TestASignalToAnAwfThatIsGoneIsATypedError(t *testing.T) {
	binary, _ := fakeAwf(t, "exit 0")
	process, err := awfexec.Start(context.Background(), binary, awfexec.Spec{Workflow: "w"})
	if err != nil {
		t.Fatal(err)
	}
	process.Wait()
	var failed *awfexec.SignalError
	if err := process.Suspend(); !errors.As(err, &failed) || errors.Unwrap(failed) == nil {
		t.Fatalf("Suspend sur un awf terminé = %v", err)
	}
}

// workflowsPathSeen runs a resume of workflow with a fake awf that notes AWF_WORKFLOWS_PATH, and returns what it noted.
func workflowsPathSeen(t *testing.T, workflow, dir string, resume bool) string {
	t.Helper()
	out := filepath.Join(t.TempDir(), "path")
	binary, _ := fakeAwf(t, `printf '%s' "${AWF_WORKFLOWS_PATH-unset}" > `+out)
	spec := awfexec.Spec{Workflow: workflow, Dir: dir}
	if resume {
		spec.ResumeRun, spec.ResumeFrom = "exec-1", "check"
	}
	run(t, binary, spec)
	raw, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

func packWorkflows(t *testing.T, root, pack string) string {
	t.Helper()
	dir := filepath.Join(root, pack, "workflows")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	return dir
}

// awf resumes a pack workflow under its name without the pack prefix and finds it only through AWF_WORKFLOWS_PATH, which
// it searches before the project and global folders: the resume of `<pack>/<name>` points it at the folder of that pack.
func TestAResumeOfAPackWorkflowPointsAwfAtTheWorkflowsOfItsPack(t *testing.T) {
	data := t.TempDir()
	t.Setenv("XDG_DATA_HOME", data)
	global := packWorkflows(t, filepath.Join(data, "awf", "workflow-packs"), "openspec-tdd")
	if got := workflowsPathSeen(t, "openspec-tdd/flow-review", t.TempDir(), true); got != global {
		t.Errorf("AWF_WORKFLOWS_PATH = %q, want %q", got, global)
	}
	// A pack of the project comes first, as for awf run.
	project := t.TempDir()
	local := packWorkflows(t, filepath.Join(project, ".awf", "workflow-packs"), "openspec-tdd")
	if got := workflowsPathSeen(t, "openspec-tdd/flow-review", project, true); got != local {
		t.Errorf("AWF_WORKFLOWS_PATH = %q, want %q", got, local)
	}
}

// A workflow that is not in a pack (the factory workflows live in the global folder), and a first run, keep the search of
// awf as it is: the variable would put another folder ahead of them.
func TestOnlyTheResumeOfAPackWorkflowSetsTheWorkflowsPath(t *testing.T) {
	data := t.TempDir()
	t.Setenv("XDG_DATA_HOME", data)
	packWorkflows(t, filepath.Join(data, "awf", "workflow-packs"), "openspec-tdd")
	for _, c := range []struct {
		workflow string
		resume   bool
	}{{"factory/ask", true}, {"ask", true}, {"openspec-tdd/flow-review", false}} {
		if got := workflowsPathSeen(t, c.workflow, t.TempDir(), c.resume); got != "unset" {
			t.Errorf("%s (resume %v): AWF_WORKFLOWS_PATH = %q", c.workflow, c.resume, got)
		}
	}
}
