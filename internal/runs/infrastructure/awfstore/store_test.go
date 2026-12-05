package awfstore_test

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gplanchat/susan/internal/runs/domain"
	"github.com/gplanchat/susan/internal/runs/infrastructure/awfstore"
)

// Same shape as the files AWF 0.11.0 writes in its states folder; the values are made up.
const running = `{
 "WorkflowID": "run-1", "WorkflowName": "apply-change", "ParentRunID": "", "Status": "running",
 "CurrentStep": "build", "ExitCode": 0,
 "States": {
  "test":  {"Name": "test",  "Status": "completed", "StartedAt": "2026-10-13T08:00:10+02:00", "CompletedAt": "2026-10-13T08:00:20+02:00"},
  "init":  {"Name": "init",  "Status": "failed",    "StartedAt": "2026-10-13T08:00:00+02:00", "CompletedAt": "2026-10-13T08:00:10+02:00"}
 },
 "StartedAt": "2026-10-13T08:00:00+02:00", "UpdatedAt": "2026-10-13T08:00:20+02:00", "CompletedAt": "0001-01-01T00:00:00Z"
}`

const finished = `{
 "WorkflowID": "run-2", "WorkflowName": "tdd-slice", "ParentRunID": "run-1", "Status": "completed",
 "CurrentStep": "done", "ExitCode": 0,
 "States": {"init": {"Name": "init", "Status": "completed", "StartedAt": "2026-10-13T09:00:00Z", "CompletedAt": "2026-10-13T09:00:05Z"}},
 "StartedAt": "2026-10-13T09:00:00Z", "UpdatedAt": "2026-10-13T09:00:05Z", "CompletedAt": "2026-10-13T09:00:05Z"
}`

func write(t *testing.T, dir, name, content string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func snapshots(t *testing.T, dir string) (map[domain.RunID]domain.Snapshot, string) {
	t.Helper()
	var logs bytes.Buffer
	store := awfstore.New(dir, slog.New(slog.NewTextHandler(&logs, nil)))
	list, err := store.Snapshots(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	byID := map[domain.RunID]domain.Snapshot{}
	for _, s := range list {
		byID[s.ID] = s
	}
	return byID, logs.String()
}

func TestTranslatesARunningRun(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "run-1.json", running)

	s := mustGet(t, dir, "run-1")

	if s.Workflow != "apply-change" || s.Status != domain.RunRunning || !s.FinishedAt.IsZero() {
		t.Fatalf("snapshot = %+v", s)
	}
	if !s.StartedAt.Equal(time.Date(2026, 10, 13, 6, 0, 0, 0, time.UTC)) {
		t.Fatalf("startedAt = %v", s.StartedAt)
	}
}

func TestOrdersStepsByStartAndAddsTheCurrentStepAsRunning(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "run-1.json", running)

	steps := mustGet(t, dir, "run-1").Steps

	names := []string{}
	for _, st := range steps {
		names = append(names, st.Name)
	}
	if strings.Join(names, ",") != "init,test,build" {
		t.Fatalf("steps = %v", names)
	}
	if steps[0].Status != domain.StepFailed || steps[2].Status != domain.StepRunning {
		t.Fatalf("steps = %+v", steps)
	}
	if !steps[2].StartedAt.Equal(steps[1].FinishedAt) {
		t.Fatalf("the running step starts when the previous one ends: %+v", steps)
	}
}

func TestAFinishedRunHasNoSyntheticStep(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "run-2.json", finished)

	s := mustGet(t, dir, "run-2")

	if s.Status != domain.RunCompleted || len(s.Steps) != 1 || s.FinishedAt.IsZero() {
		t.Fatalf("snapshot = %+v", s)
	}
}

func TestIgnoresTemporaryFilesAndOtherEntries(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "run-1.json", running)
	write(t, dir, "run-1.json.123.456.tmp", `{"WorkflowID": "half`)
	if err := os.Mkdir(filepath.Join(dir, "sub"), 0o700); err != nil {
		t.Fatal(err)
	}

	byID, logs := snapshots(t, dir)

	if len(byID) != 1 || logs != "" {
		t.Fatalf("runs=%d logs=%q", len(byID), logs)
	}
}

func TestSkipsAnUnreadableFileAndLogsIt(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "run-1.json", running)
	write(t, dir, "broken.json", `{not json`)

	byID, logs := snapshots(t, dir)

	if len(byID) != 1 || !strings.Contains(logs, "broken.json") {
		t.Fatalf("runs=%d logs=%q", len(byID), logs)
	}
}

func TestReusesTheParsedFileWhileItDoesNotChange(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "run-1.json", running)
	var logs bytes.Buffer
	store := awfstore.New(dir, slog.New(slog.NewTextHandler(&logs, nil)))
	first, _ := store.Snapshots(context.Background())

	// same size and date, different content: only a cache would not notice
	altered := strings.Replace(running, `"WorkflowName": "apply-change"`, `"WorkflowName": "apply-chunge"`, 1)
	info, _ := os.Stat(filepath.Join(dir, "run-1.json"))
	write(t, dir, "run-1.json", altered)
	if err := os.Chtimes(filepath.Join(dir, "run-1.json"), info.ModTime(), info.ModTime()); err != nil {
		t.Fatal(err)
	}
	second, _ := store.Snapshots(context.Background())

	if first[0].Workflow != second[0].Workflow {
		t.Fatalf("not cached: %q then %q", first[0].Workflow, second[0].Workflow)
	}
}

func TestReadsAgainWhenTheFileChanges(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "run-1.json", running)
	store := awfstore.New(dir, slog.New(slog.NewTextHandler(&bytes.Buffer{}, nil)))
	_, _ = store.Snapshots(context.Background())

	done := strings.Replace(running, `"Status": "running"`, `"Status": "completed"`, 1)
	write(t, dir, "run-1.json", done)
	later := time.Now().Add(time.Minute)
	_ = os.Chtimes(filepath.Join(dir, "run-1.json"), later, later)
	list, _ := store.Snapshots(context.Background())

	if list[0].Status != domain.RunCompleted {
		t.Fatalf("status = %v", list[0].Status)
	}
}

func TestReportsAnUnreadableFolderWithItsCause(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "nope")
	_, err := awfstore.New(missing, slog.New(slog.NewTextHandler(&bytes.Buffer{}, nil))).Snapshots(context.Background())

	var unreadable *awfstore.StoreUnreadableError
	if !errors.As(err, &unreadable) || unreadable.Dir != missing || !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("err = %v", err)
	}
}

func mustGet(t *testing.T, dir string, id domain.RunID) domain.Snapshot {
	t.Helper()
	byID, _ := snapshots(t, dir)
	s, ok := byID[id]
	if !ok {
		t.Fatalf("run %s missing", id)
	}
	return s
}
