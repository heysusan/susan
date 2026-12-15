package domain

import (
	"regexp"
	"strings"
	"time"
)

// Waiver lets a gate of a change pass, marked as waived, from Granted to Expires, both at 00:00 UTC.
type Waiver struct {
	Item                                  ItemID
	Project, Change, Gate, Reason, Author string
	Granted, Expires                      time.Time
}

var kebabCase = regexp.MustCompile(`^[a-z0-9]+(-[a-z0-9]+)*$`)

// NewWaiver checks a waiver granted at now for days days. A failure is an *InvalidWaiverError.
func NewWaiver(item ItemID, project, change, gate, reason, author string, days int, now time.Time) (Waiver, error) {
	switch {
	case !kebabCase.MatchString(gate):
		return Waiver{}, &InvalidWaiverError{Field: "gate"}
	case !oneLine(reason):
		return Waiver{}, &InvalidWaiverError{Field: "reason"}
	case !oneLine(author):
		return Waiver{}, &InvalidWaiverError{Field: "author"}
	case days < 1 || days > 30:
		return Waiver{}, &InvalidWaiverError{Field: "days"}
	}
	granted := day(now)
	return Waiver{
		Item: item, Project: project, Change: change, Gate: gate, Reason: reason, Author: author,
		Granted: granted, Expires: granted.AddDate(0, 0, days),
	}, nil
}

// oneLine reports whether s holds a non-blank text without line break.
func oneLine(s string) bool {
	return strings.TrimSpace(s) != "" && !strings.ContainsAny(s, "\r\n")
}

// day returns the start of the UTC day of t.
func day(t time.Time) time.Time {
	t = t.UTC()
	return time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, time.UTC)
}

// Valid reports whether the expiry day of the waiver is not before the day of now, in UTC.
func (w Waiver) Valid(now time.Time) bool { return !w.Expires.Before(day(now)) }

var registryEscaper = strings.NewReplacer(`\`, `\\`, `"`, `\"`)

// RegistryLine is the line that flow.sh waive writes to the registry.
func (w Waiver) RegistryLine() string {
	return "- {change: " + w.Change + ", gate: " + w.Gate +
		`, reason: "` + registryEscaper.Replace(w.Reason) +
		`", author: "` + registryEscaper.Replace(w.Author) +
		`", granted: ` + w.Granted.Format(time.DateOnly) +
		", expires: " + w.Expires.Format(time.DateOnly) + "}"
}
