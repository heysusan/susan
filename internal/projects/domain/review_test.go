package domain_test

import (
	"errors"
	"os"
	"testing"

	"github.com/gplanchat/susan/internal/projects/domain"
)

type severityCase struct {
	label, severity string
	want            domain.ReviewSeverity
}

func checkSeverities(t *testing.T, cases []severityCase) {
	t.Helper()
	for _, c := range cases {
		t.Run(c.label+"|"+c.severity, func(t *testing.T) {
			if got := domain.SeverityOf(c.label, c.severity); got != c.want {
				t.Errorf("SeverityOf(%q, %q) = %q, want %q", c.label, c.severity, got, c.want)
			}
		})
	}
}

// Spec review-record, scenario "Conventional Comments labels": the decoration of the label gives the severity.
func TestReviewSeverityConventionalComments(t *testing.T) {
	checkSeverities(t, []severityCase{
		{"issue (blocking)", "", domain.ReviewBlocking},
		{"issue (non-blocking)", "", domain.ReviewNonBlocking},
		{"nitpick (non-blocking)", "", domain.ReviewNitpick},
		{"Issue (Blocking)", "", domain.ReviewBlocking},
		{"suggestion (non-blocking)", "", domain.ReviewNonBlocking},
	})
}

// Spec review-record, scenario "Severities without a label": without a label, the severity decides, case-insensitively.
func TestReviewSeverityWithoutLabel(t *testing.T) {
	checkSeverities(t, []severityCase{
		{"", "Blocker", domain.ReviewBlocking},
		{"", "major", domain.ReviewNonBlocking},
		{"", "Minor", domain.ReviewNitpick},
		{"", "Nit", domain.ReviewNitpick},
	})
}

// Spec review-record, requirement "Severity of a finding": the label decides before the severity.
func TestReviewSeverityLabelFirst(t *testing.T) {
	checkSeverities(t, []severityCase{{"nitpick (non-blocking)", "Blocker", domain.ReviewNitpick}})
}

// Spec review-record, scenario "Unknown vocabulary": the finding stays unclassified.
func TestReviewSeverityUnknown(t *testing.T) {
	checkSeverities(t, []severityCase{{"praise", "info", ""}})
}

// Spec review-record, scenario "Unknown fields": the record is read with its findings, the other fields are ignored.
func TestReviewRecordIgnoresUnknownFields(t *testing.T) {
	record, err := domain.ParseReviewRecord([]byte(`{"report":"…","change":"x","status":"waiting","findings":[{"reviewer":"egm-style","label":"issue (blocking)","line":12}]}`))
	if err != nil {
		t.Fatalf("ParseReviewRecord: %v", err)
	}
	if len(record.Findings) != 1 {
		t.Fatalf("findings = %d, want 1", len(record.Findings))
	}
	f := record.Findings[0]
	if f.Reviewer != "egm-style" || f.Label != "issue (blocking)" || f.Severity != domain.ReviewBlocking {
		t.Errorf("finding = %+v, want reviewer egm-style, label issue (blocking), severity blocking", f)
	}
}

// Spec review-record, requirement "Tolerant reading of the record": a field of another type reads as empty.
func TestReviewRecordNonStringField(t *testing.T) {
	record, err := domain.ParseReviewRecord([]byte(`{"findings":[{"reviewer":"egm-design","scope":3,"severity":"Major"}]}`))
	if err != nil {
		t.Fatalf("ParseReviewRecord: %v", err)
	}
	if len(record.Findings) != 1 {
		t.Fatalf("findings = %d, want 1", len(record.Findings))
	}
	f := record.Findings[0]
	if f.Scope != "" || f.Reviewer != "egm-design" || f.RawSeverity != "Major" || f.Severity != domain.ReviewNonBlocking {
		t.Errorf("finding = %+v, want empty scope, reviewer egm-design, raw severity Major, severity non-blocking", f)
	}
}

// Spec review-record, scenario "Review without findings": three counts at 0.
func TestReviewRecordWithoutFindings(t *testing.T) {
	for _, content := range []string{`{}`, `{"findings":[]}`} {
		t.Run(content, func(t *testing.T) {
			record, err := domain.ParseReviewRecord([]byte(content))
			if err != nil {
				t.Fatalf("ParseReviewRecord: %v", err)
			}
			if len(record.Findings) != 0 {
				t.Errorf("findings = %d, want 0", len(record.Findings))
			}
			if got := record.Counts(); got != (domain.ReviewCounts{}) {
				t.Errorf("Counts() = %+v, want all 0", got)
			}
		})
	}
}

// Spec review-record, scenario "Corrupt record": a content that is not an object with a findings array is no record.
func TestReviewRecordInvalid(t *testing.T) {
	for _, content := range []string{`{`, `null`, ` null `, `[]`, `"x"`, `{"findings":{}}`, `{"findings":[1]}`, `{"findings":[null]}`} {
		t.Run(content, func(t *testing.T) {
			_, err := domain.ParseReviewRecord([]byte(content))
			var invalid *domain.InvalidReviewRecordError
			if !errors.As(err, &invalid) {
				t.Fatalf("ParseReviewRecord(%q) error = %v, want *InvalidReviewRecordError", content, err)
			}
			if invalid.Err == nil || errors.Unwrap(err) != invalid.Err {
				t.Errorf("Unwrap = %v, want the cause %v", errors.Unwrap(err), invalid.Err)
			}
		})
	}
}

// Spec review-record, scenario "Reviewed change": an unclassified finding counts in no severity.
func TestReviewCounts(t *testing.T) {
	record := domain.ReviewRecord{Findings: []domain.ReviewFinding{
		{Severity: domain.ReviewBlocking},
		{Severity: domain.ReviewNitpick},
		{Severity: domain.ReviewBlocking},
		{Severity: domain.ReviewNonBlocking},
		{Severity: ""},
		{Severity: domain.ReviewNitpick},
		{Severity: domain.ReviewNitpick},
	}}
	if got, want := record.Counts(), (domain.ReviewCounts{Blocking: 2, NonBlocking: 1, Nitpick: 3}); got != want {
		t.Errorf("Counts() = %+v, want %+v", got, want)
	}
}

// Spec change-reviews, requirement "Review read from the drafting branch", scenarios "Review waiting for a decision",
// "Status outside the known values" and "Record without status": run, commit and status are read as the strings the
// file gives, empty when absent or not a string.
func TestReviewRecordHeader(t *testing.T) {
	fixture, err := os.ReadFile("testdata/egm-review.json")
	if err != nil {
		t.Fatalf("read fixture: %v", err)
	}
	cases := []struct {
		name, content, run, commit, status string
	}{
		{"review waiting for a decision", string(fixture), "320cffbb-a0d2-467e-a50a-117ab6cc9740", "c8da49204b3a1b948a90b772e64c2a791d31a8fb", "waiting"},
		{"status outside the known values", `{"status":"reviewing","findings":[]}`, "", "", "reviewing"},
		{"status that is not a string", `{"status":3}`, "", "", ""},
		{"record without status", `{}`, "", "", ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			record, err := domain.ParseReviewRecord([]byte(c.content))
			if err != nil {
				t.Fatalf("ParseReviewRecord: %v", err)
			}
			if record.Run != c.run || record.Commit != c.commit || record.Status != c.status {
				t.Errorf("run, commit, status = %q, %q, %q, want %q, %q, %q", record.Run, record.Commit, record.Status, c.run, c.commit, c.status)
			}
		})
	}
}
