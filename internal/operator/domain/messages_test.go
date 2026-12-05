package domain_test

import (
	"testing"
	"time"

	"github.com/gplanchat/susan/internal/operator/domain"
)

// Spec run-event-relay, « Ingestion idempotente » : un message s'identifie par le run, son émetteur et un numéro de séquence.
func TestASequenceNumberBelongsToItsEmitter(t *testing.T) {
	run := running(t)
	if !run.TakeSeq(domain.EmitterAgent, 1) || !run.TakeSeq(domain.EmitterPlugin, 1) {
		t.Fatal("the same number from two emitters names two messages: both are new")
	}
	if run.TakeSeq(domain.EmitterAgent, 1) {
		t.Error("a number already taken for its emitter is a replay")
	}
	if !run.TakeSeq(domain.EmitterAgent, 2) {
		t.Error("the next number of the emitter is new")
	}
	if run.LastSeqOf(domain.EmitterAgent) != 2 || run.LastSeqOf(domain.EmitterPlugin) != 1 || run.LastSeqOf(domain.EmitterCollector) != 0 {
		t.Errorf("last numbers: agent %d, plugin %d, collector %d", run.LastSeqOf(domain.EmitterAgent), run.LastSeqOf(domain.EmitterPlugin), run.LastSeqOf(domain.EmitterCollector))
	}
}

func TestAFinishedRunTakesNoSequenceNumber(t *testing.T) {
	run := running(t)
	if err := run.Finish(domain.Outcome{}, at(9)); err != nil {
		t.Fatal(err)
	}
	if run.TakeSeq(domain.EmitterAgent, 1) {
		t.Error("a finished run took a message")
	}
}

func TestTheNumbersOfEveryEmitterSurviveASnapshot(t *testing.T) {
	run := running(t)
	for seq := uint64(1); seq <= 4; seq++ {
		run.TakeSeq(domain.EmitterAgent, seq)
	}
	for seq := uint64(1); seq <= 7; seq++ {
		run.TakeSeq(domain.EmitterCollector, seq)
	}
	snap := run.Snapshot()
	snap.Seqs[domain.EmitterCollector] = 99 // the snapshot shares nothing with the run
	if run.LastSeqOf(domain.EmitterCollector) != 7 {
		t.Fatal("changing the snapshot changed the run")
	}
	restored, err := domain.Restore(run.Snapshot())
	if err != nil {
		t.Fatal(err)
	}
	if restored.LastSeqOf(domain.EmitterAgent) != 4 || restored.LastSeqOf(domain.EmitterCollector) != 7 || restored.LastSeq() != 4 {
		t.Errorf("restored: agent %d, collector %d, legacy %d", restored.LastSeqOf(domain.EmitterAgent), restored.LastSeqOf(domain.EmitterCollector), restored.LastSeq())
	}
}

// Spec run-event-relay : quand le plugin et nexus-agent rapportent le même changement d'étape, un seul est appliqué.
func TestTheSameStepChangeReportedByTwoEmittersCountsOnce(t *testing.T) {
	var seen domain.Transitions
	end := time.Date(2026, 11, 12, 10, 0, 0, 0, time.UTC)
	if !seen.New("red", "step.completed", end) {
		t.Fatal("the first report of a step change is new")
	}
	// The plugin and the agent run on the same clock; their times for one change differ by the time awf takes to write its file.
	if seen.New("red", "step.completed", end.Add(300*time.Millisecond)) {
		t.Error("the same change, reported by the other emitter a moment later, counted twice")
	}
	if seen.New("red", "step.completed", end.Add(-time.Second)) {
		t.Error("a late report of the same change counted")
	}
	if !seen.New("green", "step.completed", end) {
		t.Error("the same status on another step is another change")
	}
	if !seen.New("red", "step.failed", end.Add(time.Millisecond)) {
		t.Error("another status on the same step is another change")
	}
}

// A step in a loop ends several times: each end is a change of its own.
func TestAStepThatRunsAgainIsReportedAgain(t *testing.T) {
	var seen domain.Transitions
	first := time.Date(2026, 11, 12, 10, 0, 0, 0, time.UTC)
	seen.New("loop", "step.completed", first)
	if !seen.New("loop", "step.completed", first.Add(5*time.Second)) {
		t.Error("the second end of a step that ran again was taken for a duplicate")
	}
}

func TestAReportWithoutATimeIsADuplicateOnlyOfTheSameChange(t *testing.T) {
	var seen domain.Transitions
	if !seen.New("red", "step.completed", time.Time{}) || seen.New("red", "step.completed", time.Time{}) {
		t.Error("without a time, the same change twice in a row is one change")
	}
	if !seen.New("red", "step.started", time.Time{}) {
		t.Error("without a time, another status is another change")
	}
}

// Spec run-event-relay : un numéro déjà reçu est un rejeu, un numéro en avance révèle un trou.
func TestAMessageIsNewAReplayOrAheadOfItsSequence(t *testing.T) {
	run := running(t)
	if v := run.Judge(domain.EmitterAgent, 1); v != domain.Fresh {
		t.Fatalf("message 1 of an emitter that sent nothing: %v, want fresh", v)
	}
	run.TakeSeq(domain.EmitterAgent, 1)
	for seq, want := range map[uint64]domain.Verdict{1: domain.Replay, 2: domain.Fresh, 3: domain.Gap, 9: domain.Gap} {
		if v := run.Judge(domain.EmitterAgent, seq); v != want {
			t.Errorf("message %d after message 1: %v, want %v", seq, v, want)
		}
	}
	if v := run.Judge(domain.EmitterPlugin, 2); v != domain.Gap {
		t.Errorf("message 2 of another emitter that sent nothing: %v, want a gap", v)
	}
}

func TestAMessageAheadOfItsSequenceIsNotTaken(t *testing.T) {
	run := running(t)
	run.TakeSeq(domain.EmitterAgent, 1)
	if run.TakeSeq(domain.EmitterAgent, 3) {
		t.Fatal("message 3 was taken although message 2 never came")
	}
	if run.LastSeqOf(domain.EmitterAgent) != 1 {
		t.Errorf("last number %d after a refused message, want 1", run.LastSeqOf(domain.EmitterAgent))
	}
}

// Spec run-event-relay, « Perte déclarée et enregistrée ».
func TestADeclaredLossIsRecordedAndTheSequenceGoesOnAfterIt(t *testing.T) {
	run := running(t)
	for seq := uint64(1); seq <= 4; seq++ {
		run.TakeSeq(domain.EmitterAgent, seq)
	}
	if !run.DeclareLost(domain.EmitterAgent, 5, 6) {
		t.Fatal("the loss of the messages that follow the last one received was not recorded")
	}
	if !run.TakeSeq(domain.EmitterAgent, 7) {
		t.Error("message 7 was refused after messages 5 to 6 were declared lost")
	}
	want := []domain.Loss{{Emitter: domain.EmitterAgent, First: 5, Last: 6}}
	if got := run.Losses(); len(got) != 1 || got[0] != want[0] {
		t.Errorf("losses %v, want %v", got, want)
	}
	if run.LostCount(domain.EmitterAgent) != 2 || run.LostCount(domain.EmitterPlugin) != 0 {
		t.Errorf("lost: agent %d, plugin %d", run.LostCount(domain.EmitterAgent), run.LostCount(domain.EmitterPlugin))
	}
}

func TestALossIsDeclaredOnceAndOnlyForMessagesNotReceived(t *testing.T) {
	run := running(t)
	for seq := uint64(1); seq <= 4; seq++ {
		run.TakeSeq(domain.EmitterAgent, seq)
	}
	if run.DeclareLost(domain.EmitterAgent, 2, 3) {
		t.Error("messages already received were recorded as lost")
	}
	// A range that starts inside what was received only loses what follows.
	if !run.DeclareLost(domain.EmitterAgent, 3, 6) || run.LostCount(domain.EmitterAgent) != 2 {
		t.Errorf("lost %d after a range that overlaps the messages received, want the 2 that follow", run.LostCount(domain.EmitterAgent))
	}
	if run.DeclareLost(domain.EmitterAgent, 5, 6) {
		t.Error("the same loss declared again was recorded twice")
	}
	// A range that leaves a hole before it is not a loss the run can place: the hole comes first.
	if run.DeclareLost(domain.EmitterAgent, 9, 9) || run.LastSeqOf(domain.EmitterAgent) != 6 {
		t.Error("a loss declared beyond a gap was recorded")
	}
	if run.DeclareLost(domain.EmitterAgent, 8, 7) {
		t.Error("a range whose end comes before its start was recorded")
	}
}

func TestTwoLossesThatFollowEachOtherAreOneRange(t *testing.T) {
	run := running(t)
	run.DeclareLost(domain.EmitterPlugin, 1, 2)
	run.DeclareLost(domain.EmitterPlugin, 3, 5)
	if got := run.Losses(); len(got) != 1 || got[0] != (domain.Loss{Emitter: domain.EmitterPlugin, First: 1, Last: 5}) {
		t.Errorf("losses %v, want one range from 1 to 5", got)
	}
}

func TestTheLossesAreBoundedButTheirCountStaysExact(t *testing.T) {
	run := running(t)
	next := uint64(1)
	for i := 0; i < 200; i++ {
		run.DeclareLost(domain.EmitterAgent, next, next)
		run.TakeSeq(domain.EmitterAgent, next+1)
		next += 2
	}
	if len(run.Losses()) > domain.MaxLosses {
		t.Errorf("%d ranges kept, want at most %d", len(run.Losses()), domain.MaxLosses)
	}
	if run.LostCount(domain.EmitterAgent) != 200 {
		t.Errorf("lost count %d, want 200", run.LostCount(domain.EmitterAgent))
	}
}

func TestALossDoesNotKeepTheRunFromFinishing(t *testing.T) {
	run := running(t)
	run.DeclareLost(domain.EmitterAgent, 1, 5)
	if !run.TakeSeq(domain.EmitterAgent, 6) {
		t.Fatal("the message that carries the result was refused after a loss")
	}
	if err := run.Finish(domain.Outcome{ExitCode: 3}, at(9)); err != nil || run.State() != domain.Failed || *run.ExitCode() != 3 {
		t.Fatalf("the run did not end with the reported exit code: %v, %v", run.State(), err)
	}
	if run.DeclareLost(domain.EmitterAgent, 7, 8) {
		t.Error("a finished run recorded a loss")
	}
}

func TestTheLossesSurviveASnapshot(t *testing.T) {
	run := running(t)
	run.DeclareLost(domain.EmitterCollector, 1, 3)
	restored, err := domain.Restore(run.Snapshot())
	if err != nil {
		t.Fatal(err)
	}
	if restored.LostCount(domain.EmitterCollector) != 3 || len(restored.Losses()) != 1 || restored.LastSeqOf(domain.EmitterCollector) != 3 {
		t.Errorf("restored: lost %d, ranges %v, last %d", restored.LostCount(domain.EmitterCollector), restored.Losses(), restored.LastSeqOf(domain.EmitterCollector))
	}
}

// Le serveur regroupe une rafale d'événements d'étape et n'applique que le dernier : ce message vaut pour une plage de numéros.
func TestAMessageThatStandsForARangeIsJudgedOnItsFirstNumber(t *testing.T) {
	run := running(t)
	run.TakeSeq(domain.EmitterAgent, 1)
	for name, c := range map[string]struct {
		first, last uint64
		want        domain.Verdict
	}{
		"the range that follows":           {2, 9, domain.Fresh},
		"a range that overlaps what came":  {1, 9, domain.Fresh},
		"a range already received":         {1, 1, domain.Replay},
		"a range that leaves a hole first": {3, 9, domain.Gap},
	} {
		if got := run.JudgeRange(domain.EmitterAgent, c.first, c.last); got != c.want {
			t.Errorf("%s: %v, want %v", name, got, c.want)
		}
	}
	if run.TakeThrough(domain.EmitterAgent, 3, 9) || run.LastSeqOf(domain.EmitterAgent) != 1 {
		t.Error("a range that leaves a hole was taken")
	}
	if !run.TakeThrough(domain.EmitterAgent, 2, 9) || run.LastSeqOf(domain.EmitterAgent) != 9 {
		t.Errorf("the range that follows was not taken up to its last number: %d", run.LastSeqOf(domain.EmitterAgent))
	}
}

func TestSeeStepFollowsTheTimeOfTheEventAndRefusesAFinishedRun(t *testing.T) {
	run := running(t)
	if err := run.SeeStep("red", at(10)); err != nil || run.CurrentStep() != "red" {
		t.Fatalf("step %q, %v", run.CurrentStep(), err)
	}
	_ = run.SeeStep("init", at(5)) // older than what set the current step
	if run.CurrentStep() != "red" {
		t.Errorf("an older event brought the step back to %q", run.CurrentStep())
	}
	_ = run.SeeStep("green", time.Time{}) // without a time the step is set as is
	if run.CurrentStep() != "green" {
		t.Errorf("step %q, want green", run.CurrentStep())
	}
	if err := run.Finish(domain.Outcome{}, at(20)); err != nil {
		t.Fatal(err)
	}
	if err := run.SeeStep("late", at(30)); err == nil {
		t.Error("a finished run took a step")
	}
}
