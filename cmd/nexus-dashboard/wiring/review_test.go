package wiring

import (
	"context"
	"errors"
	"testing"

	projdomain "github.com/gplanchat/susan/internal/projects/domain"
)

const reviewPath = "openspec/changes/export-csv/egm-review.json"

// reviewFile is a review record holding one finding per given severity, with the label left empty.
func reviewFile(severities ...string) string {
	content := `{"report": "EGM review", "findings": [`
	for i, severity := range severities {
		if i > 0 {
			content += ","
		}
		content += `{"reviewer": "egm-design", "severity": "` + severity + `", "label": "", "scope": "design.md", "finding": "f", "recommendation": "r"}`
	}
	return content + "]}"
}

func reviewRecord(t *testing.T, r *ChangeReader, project string) (projdomain.ReviewRecord, bool) {
	t.Helper()
	record, found, err := r.ReviewRecord(context.Background(), project, "export-csv")
	if err != nil {
		t.Fatalf("ReviewRecord(%s, export-csv) err = %v", project, err)
	}
	return record, found
}

func TestReviewRecordOnTheDraftingBranch(t *testing.T) {
	forge := newChangeForge()
	forge.files[forge.branch("main")][reviewPath] = reviewFile()
	forge.files[forge.branch(draftingBranch)][reviewPath] = reviewFile("Blocker")

	record, found := reviewRecord(t, newChangeReader(forge, startClock()), "susan")

	if !found {
		t.Fatalf("found = false, want the record of %s", draftingBranch)
	}
	if len(record.Findings) != 1 || record.Findings[0].Severity != projdomain.ReviewBlocking {
		t.Errorf("findings = %+v, want the one blocking finding of %s, not the empty record of main", record.Findings, draftingBranch)
	}
}

func TestReviewRecordOnMain(t *testing.T) {
	forge := newChangeForge()
	forge.files[forge.branch("main")][reviewPath] = reviewFile("Major")

	record, found := reviewRecord(t, newChangeReader(forge, startClock()), "susan")

	if !found {
		t.Fatalf("found = false, want the record of main: the drafting branch no longer exists")
	}
	if len(record.Findings) != 1 || record.Findings[0].Severity != projdomain.ReviewNonBlocking {
		t.Errorf("findings = %+v, want the one non-blocking finding of main", record.Findings)
	}
}

func TestReviewRecordArchived(t *testing.T) {
	forge := newChangeForge()
	forge.files[forge.branch("main")]["openspec/changes/archive/2026-12-01-export-csv/egm-review.json"] = reviewFile("Blocker")

	record, found := reviewRecord(t, newChangeReader(forge, startClock()), "susan")

	if found {
		t.Errorf("found = true with %+v, want false: the record lies under the archive folder only", record)
	}
	if forge.calls == 0 {
		t.Errorf("forge calls = 0, want the heads and the record path read on the forge")
	}
}

func TestReviewRecordUntrackedProject(t *testing.T) {
	forge := newChangeForge()
	forge.files[forge.branch("main")][reviewPath] = reviewFile("Blocker")
	r := readerWith(forge, startClock(), changeDirectory{"other": "gplanchat/other"})

	_, found := reviewRecord(t, r, "susan")

	if found {
		t.Errorf("found = true, want false for a project the directory does not list")
	}
	if forge.calls != 0 {
		t.Errorf("forge calls = %d, want none for a project without repository on the forge", forge.calls)
	}
}

func TestReviewRecordCorrupt(t *testing.T) {
	forge := newChangeForge()
	forge.files[forge.branch("main")][reviewPath] = "{"

	_, _, err := newChangeReader(forge, startClock()).ReviewRecord(context.Background(), "susan", "export-csv")

	var invalid *projdomain.InvalidReviewRecordError
	if !errors.As(err, &invalid) {
		t.Errorf("err = %v, want a *domain.InvalidReviewRecordError", err)
	}
}

func TestReviewRecordForgeError(t *testing.T) {
	forge := newChangeForge()
	forge.branch("main")
	boom := errors.New("forge down")
	forge.err = boom

	_, _, err := newChangeReader(forge, startClock()).ReviewRecord(context.Background(), "susan", "export-csv")

	var problem *ReviewRecordReadError
	if !errors.As(err, &problem) {
		t.Fatalf("err = %v, want a *ReviewRecordReadError", err)
	}
	if !errors.Is(err, boom) {
		t.Errorf("errors.Is(err, forge error) = false, want the forge error as cause")
	}
	if problem.Repository != repo || problem.Change != "export-csv" {
		t.Errorf("error = %+v, want repository %s and change export-csv", problem, repo)
	}
}
