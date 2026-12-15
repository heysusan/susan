package statewatch_test

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gplanchat/susan/internal/agent/domain"
	"github.com/gplanchat/susan/internal/agent/infrastructure/statewatch"
)

func write(t *testing.T, dir, name, content string) {
	t.Helper()
	// AWF écrit dans un fichier temporaire puis renomme : le test fait de même.
	tmp := filepath.Join(dir, name+".tmp")
	if err := os.WriteFile(tmp, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(tmp, filepath.Join(dir, name)); err != nil {
		t.Fatal(err)
	}
}

func next(t *testing.T, events <-chan domain.StepEvent) domain.StepEvent {
	t.Helper()
	select {
	case e, ok := <-events:
		if !ok {
			t.Fatal("flux fermé avant l'événement attendu")
		}
		return e
	case <-time.After(3 * time.Second):
		t.Fatal("aucun événement reçu")
		return domain.StepEvent{}
	}
}

const running = `{"WorkflowID":"r1","WorkflowName":"demo","Status":"running","CurrentStep":"red","StartedAt":"2026-10-14T09:00:00Z","States":{}}`

const afterRed = `{"WorkflowID":"r1","WorkflowName":"demo","Status":"running","CurrentStep":"green","StartedAt":"2026-10-14T09:00:00Z",
"States":{"red":{"Name":"red","Status":"completed","StartedAt":"2026-10-14T09:00:01Z","CompletedAt":"2026-10-14T09:00:05Z","TokensUsed":4200,"Output":"SECRET-OUTPUT","Env":{"TOKEN":"SECRET-ENV"}}}}`

func TestEventsFollowTheStateFileWithIncreasingSequence(t *testing.T) {
	dir := t.TempDir()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	events := statewatch.Watch(ctx, dir, 10*time.Millisecond)

	write(t, dir, "r1.json", running)
	first := next(t, events)
	write(t, dir, "r1.json", afterRed)
	second := next(t, events)
	third := next(t, events)

	if first.Seq != 1 || first.Step != "red" || first.Status != domain.StepRunning {
		t.Fatalf("premier événement : %+v", first)
	}
	if second.Seq != 2 || second.Step != "red" || second.Status != domain.StepCompleted || second.Usage == nil || second.Usage.TotalTokens != 4200 {
		t.Fatalf("deuxième événement : %+v", second)
	}
	if third.Seq != 3 || third.Step != "green" || third.Status != domain.StepRunning {
		t.Fatalf("troisième événement : %+v", third)
	}
}

func TestNoEventCarriesTheOutputOrTheEnvironmentOfAStep(t *testing.T) {
	dir := t.TempDir()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	events := statewatch.Watch(ctx, dir, 10*time.Millisecond)

	write(t, dir, "r1.json", afterRed)
	for i := 0; i < 2; i++ {
		if text := fmt.Sprintf("%+v", next(t, events)); contains(text, "SECRET") {
			t.Fatalf("un événement contient une donnée du fichier d'état : %s", text)
		}
	}
}

func TestAnUnreadableFileIsRetriedAtTheNextTick(t *testing.T) {
	dir := t.TempDir()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	events := statewatch.Watch(ctx, dir, 10*time.Millisecond)

	write(t, dir, "r1.json", `{"WorkflowID":`) // fichier tronqué
	time.Sleep(50 * time.Millisecond)
	write(t, dir, "r1.json", running)

	if e := next(t, events); e.Step != "red" {
		t.Fatalf("attendu red après la réécriture, reçu %+v", e)
	}
}

func TestTheStreamClosesWhenTheContextEnds(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	events := statewatch.Watch(ctx, t.TempDir(), 10*time.Millisecond)
	cancel()

	select {
	case _, ok := <-events:
		if ok {
			t.Fatal("aucun événement attendu")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("le flux ne s'est pas fermé")
	}
}

func contains(s, sub string) bool {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return true
		}
	}
	return false
}

// Le fichier est celui qu'écrit awf 0.11.7 pour un workflow dont l'étape écrit une demande sur sa sortie puis sort en code 75
// (constat 59) : la sortie y est conservée, la demande en sort sans que le journal de l'étape soit retransmis.
func TestARequestWrittenOnAStepOutputByARealAwfComesOutOfTheStateFile(t *testing.T) {
	raw, err := os.ReadFile("testdata/state-awf-0.11.7-request.json")
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	events := statewatch.Watch(ctx, dir, 10*time.Millisecond)

	write(t, dir, "r1.json", string(raw))
	e := next(t, events)

	if e.Step != "pause" || e.Status != domain.StepFailed || e.Request == nil || e.RequestErr != nil {
		t.Fatalf("événement : %+v", e)
	}
	if e.Request.Kind != "decision" || e.Request.ResumeStep != "use" || e.Request.QuestionID != "use" || len(e.Request.Options) != 2 {
		t.Errorf("demande : %+v", e.Request)
	}
	if contains(fmt.Sprintf("%+v", e), "journal de l") {
		t.Errorf("le journal de l'étape est dans l'événement : %+v", e)
	}
}

func TestAStateFileOfASubWorkflowCarriesItsExecutionAndItsParent(t *testing.T) {
	dir := t.TempDir()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	events := statewatch.Watch(ctx, dir, 10*time.Millisecond)

	write(t, dir, "child.json", `{"WorkflowID":"child-1","WorkflowName":"sub","ParentRunID":"parent-1","Status":"running","CurrentStep":"a","StartedAt":"2026-11-02T09:00:00Z","States":{}}`)
	e := next(t, events)

	if e.Execution != "child-1" || e.ParentRun != "parent-1" || e.Step != "sub/a" {
		t.Fatalf("événement : %+v", e)
	}
}

// The event of a failed step carries its stdout and its stderr, read from the state file or, for a long output, from the
// files AWF names; the agent bounds and masks them before it sends anything.
func TestTheEventOfAFailedStepCarriesItsOutput(t *testing.T) {
	dir := t.TempDir()
	long := filepath.Join(t.TempDir(), "init.stderr")
	if err := os.WriteFile(long, []byte("first\nInvalid input\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	events := statewatch.Watch(ctx, dir, 10*time.Millisecond)
	write(t, dir, "r1.json", `{"WorkflowID":"r1","WorkflowName":"demo","Status":"failed","StartedAt":"2026-10-14T09:00:00Z",
"States":{"init":{"Name":"init","Status":"failed","StartedAt":"2026-10-14T09:00:01Z","CompletedAt":"2026-10-14T09:00:02Z","Output":"checking\n","Stderr":"","StderrPath":"`+long+`","Truncated":true}}}`)
	e := next(t, events)
	if e.Status != domain.StepFailed || e.Stdout != "checking\n" || e.Stderr != "first\nInvalid input\n" {
		t.Fatalf("event = %+v", e)
	}
}

// The Model of a step in the state file of awf (v0.13.2-susan.1) reaches the usage of its completed event.
func TestTheModelOfAStepComesOutOfTheStateFile(t *testing.T) {
	dir := t.TempDir()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	events := statewatch.Watch(ctx, dir, 10*time.Millisecond)

	write(t, dir, "r1.json", running)
	next(t, events)
	write(t, dir, "r1.json", `{"WorkflowID":"r1","WorkflowName":"demo","Status":"running","CurrentStep":"green","StartedAt":"2026-10-14T09:00:00Z",
"States":{"red":{"Name":"red","Status":"completed","StartedAt":"2026-10-14T09:00:01Z","CompletedAt":"2026-10-14T09:00:05Z","TokensUsed":4200,"CostUSD":0.12,"Model":"claude-opus-4-5"}}}`)
	completed := next(t, events)

	if completed.Usage == nil || completed.Usage.Model != "claude-opus-4-5" {
		t.Fatalf("usage = %+v, want the model claude-opus-4-5", completed.Usage)
	}
}

// stateFixture reads a state file of testdata, with @OUTPUT_PATH@ replaced by the absolute path of the file of output that
// AWF would name.
func stateFixture(t *testing.T, name string) []byte {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	output, err := filepath.Abs(filepath.Join("testdata", "answer-input-output-path.stdout"))
	if err != nil {
		t.Fatal(err)
	}
	return []byte(strings.ReplaceAll(string(raw), "@OUTPUT_PATH@", output))
}

// Spec run-agent, requirement "Answer under the input the question names": the input is the one of the request line of the
// last finished step of the state file (design D4).
func TestRestoreAnswerInput(t *testing.T) {
	cases := []struct {
		name, fixture, want string
	}{
		{"the request line of the last step gives its input", "answer-input-last-step.json", "egm_decision"},
		{"a request line without input gives an empty name", "answer-input-none.json", ""},
		{"the later of two finished steps wins whatever their order in the file", "answer-input-reverse-order.json", "egm_decision"},
		{"an empty output is read from the file named by OutputPath", "answer-input-output-path.json", "egm_decision"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, err := statewatch.Store{Dir: t.TempDir()}.AnswerInput(stateFixture(t, c.fixture))
			if err != nil {
				t.Fatalf("AnswerInput: %v", err)
			}
			if got != c.want {
				t.Errorf("AnswerInput = %q, want %q", got, c.want)
			}
		})
	}
}
