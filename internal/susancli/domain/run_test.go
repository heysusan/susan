package domain_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/gplanchat/susan/internal/susancli/domain"
)

func example(t *testing.T, name string) []byte {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("..", "..", "..", "docs", "susan", "examples", name))
	if err != nil {
		t.Fatal(err)
	}
	return data
}

// The run reads and writes the shape of docs/susan/output.schema.json: what the operator sends is what susan prints.
func TestRunRoundTripsTheContractExamples(t *testing.T) {
	for _, name := range []string{"run.json", "run-failed.json"} {
		data := example(t, name)
		var run domain.Run
		if err := json.Unmarshal(data, &run); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		back, err := json.Marshal(run)
		if err != nil {
			t.Fatal(err)
		}
		var want, got any
		_ = json.Unmarshal(data, &want)
		_ = json.Unmarshal(back, &got)
		if !reflect.DeepEqual(want, got) {
			t.Errorf("%s:\n got %s\nwant %s", name, back, data)
		}
	}
}

func TestRunDecodesQueuedAndFailedFields(t *testing.T) {
	var queued, failed domain.Run
	if err := json.Unmarshal(example(t, "run.json"), &queued); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(example(t, "run-failed.json"), &failed); err != nil {
		t.Fatal(err)
	}
	if queued.State != domain.Queued || queued.QueuePosition == nil || *queued.QueuePosition != 2 || queued.ExitCode != nil || queued.StartedAt != nil {
		t.Errorf("queued: %+v", queued)
	}
	if failed.State != domain.Failed || failed.QueuePosition != nil || failed.ExitCode == nil || *failed.ExitCode != 30 || failed.FinishedAt == nil {
		t.Errorf("failed: %+v", failed)
	}
	if !reflect.DeepEqual(queued.Inputs, []string{"change", "max_tasks"}) {
		t.Errorf("inputs: %v", queued.Inputs)
	}
}

// A source that gives only a total leaves the breakdown unknown; the type does not invent one.
func TestBreakdownIsUnknownWhenTheSourceGivesOnlyATotal(t *testing.T) {
	var queued, failed domain.Run
	_ = json.Unmarshal(example(t, "run.json"), &queued)
	_ = json.Unmarshal(example(t, "run-failed.json"), &failed)
	if queued.Usage.Breakdown != nil {
		t.Errorf("breakdown = %+v, want unknown", queued.Usage.Breakdown)
	}
	if b := failed.Usage.Breakdown; b == nil || b.Input != 150000 || b.Output != 12430 || b.Cache != 50000 || failed.Usage.Total != 212430 {
		t.Errorf("usage = %+v", failed.Usage)
	}
}

func TestRunRefusesAnUnknownState(t *testing.T) {
	var run domain.Run
	if err := json.Unmarshal([]byte(`{"id":"x","state":"exploded"}`), &run); err == nil {
		t.Fatal("an unknown state must be refused")
	}
}

func TestTerminalStates(t *testing.T) {
	terminal := map[domain.State]bool{domain.Completed: true, domain.Failed: true, domain.Cancelled: true, domain.Lost: true}
	for _, s := range []domain.State{domain.Queued, domain.Starting, domain.Running, domain.Completed, domain.Failed, domain.Cancelled, domain.Lost} {
		if s.Terminal() != terminal[s] {
			t.Errorf("%s: terminal = %v", s, s.Terminal())
		}
	}
}
