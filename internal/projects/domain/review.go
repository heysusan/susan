package domain

import (
	"bytes"
	"encoding/json"
	"reflect"
	"strings"
)

// ReviewSeverity is the severity of a finding of the EGM review record, on one scale.
type ReviewSeverity string

const (
	ReviewBlocking    ReviewSeverity = "blocking"
	ReviewNonBlocking ReviewSeverity = "non-blocking"
	ReviewNitpick     ReviewSeverity = "nitpick"
)

// ReviewFinding is one finding of the EGM review record; Severity is empty when the finding is unclassified.
type ReviewFinding struct {
	Reviewer, Label, Scope, Finding, Recommendation, RawSeverity string
	Severity                                                     ReviewSeverity
}

// ReviewRecord is the EGM review record of a change.
type ReviewRecord struct {
	Run, Commit, Status string
	Findings            []ReviewFinding
}

// ReviewCounts is the number of findings of a review record in each severity.
type ReviewCounts struct{ Blocking, NonBlocking, Nitpick int }

// ParseReviewRecord reads the content of egm-review.json. Unknown fields are ignored, a field
// that is not a string reads as empty, and a content that is not an object with a findings array
// gives an *InvalidReviewRecordError.
func ParseReviewRecord(content []byte) (ReviewRecord, error) {
	// A top-level null decodes without error, so the first byte is checked before the decoding.
	if trimmed := bytes.TrimSpace(content); len(trimmed) == 0 || trimmed[0] != '{' {
		return ReviewRecord{}, &InvalidReviewRecordError{Err: &json.UnmarshalTypeError{Value: "not an object", Type: reflect.TypeOf(ReviewRecord{})}}
	}
	var raw struct {
		Run      any              `json:"run"`
		Commit   any              `json:"commit"`
		Status   any              `json:"status"`
		Findings []map[string]any `json:"findings"`
	}
	if err := json.Unmarshal(content, &raw); err != nil {
		return ReviewRecord{}, &InvalidReviewRecordError{Err: err}
	}
	run, _ := raw.Run.(string)
	commit, _ := raw.Commit.(string)
	status, _ := raw.Status.(string)
	record := ReviewRecord{Run: run, Commit: commit, Status: status, Findings: make([]ReviewFinding, 0, len(raw.Findings))}
	for _, fields := range raw.Findings {
		if fields == nil {
			// A null finding is not an object: the record is refused like one whose finding is a number.
			return ReviewRecord{}, &InvalidReviewRecordError{Err: &json.UnmarshalTypeError{Value: "null finding", Type: reflect.TypeOf(ReviewFinding{})}}
		}
		// A value of another type reads as the empty string: the read of the record is tolerant.
		text := func(name string) string {
			s, _ := fields[name].(string)
			return s
		}
		f := ReviewFinding{
			Reviewer:       text("reviewer"),
			Label:          text("label"),
			Scope:          text("scope"),
			Finding:        text("finding"),
			Recommendation: text("recommendation"),
			RawSeverity:    text("severity"),
		}
		f.Severity = SeverityOf(f.Label, f.RawSeverity)
		record.Findings = append(record.Findings, f)
	}
	return record, nil
}

// SeverityOf maps the label and the severity of a finding to one severity, label first, case-insensitively: a Conventional
// Comments label (nitpick, then the decorations between parentheses), then the severities Blocker, Major, Minor and Nit.
// Anything else gives the empty severity.
func SeverityOf(label, severity string) ReviewSeverity {
	label = strings.ToLower(strings.TrimSpace(label))
	word, rest, _ := strings.Cut(label, "(")
	if strings.TrimSpace(word) == "nitpick" {
		return ReviewNitpick
	}
	decorations, _, _ := strings.Cut(rest, ")")
	var nonBlocking, blocking bool
	for _, d := range strings.Split(decorations, ",") {
		switch strings.TrimSpace(d) {
		case "non-blocking":
			nonBlocking = true
		case "blocking":
			blocking = true
		}
	}
	switch {
	case nonBlocking:
		return ReviewNonBlocking
	case blocking:
		return ReviewBlocking
	}
	switch strings.ToLower(strings.TrimSpace(severity)) {
	case "blocker":
		return ReviewBlocking
	case "major":
		return ReviewNonBlocking
	case "minor", "nit":
		return ReviewNitpick
	}
	return ""
}

// Counts counts the classified findings of the record by severity.
func (r ReviewRecord) Counts() ReviewCounts {
	var c ReviewCounts
	for _, f := range r.Findings {
		switch f.Severity {
		case ReviewBlocking:
			c.Blocking++
		case ReviewNonBlocking:
			c.NonBlocking++
		case ReviewNitpick:
			c.Nitpick++
		}
	}
	return c
}
