package domain_test

import (
	"errors"
	"regexp"
	"testing"
	"time"

	"github.com/gplanchat/susan/internal/projects/domain"
)

// grantDay is the day of scenario « Waiver granted », in the middle of the day to check the dates drop the time.
var grantDay = time.Date(2026, 12, 1, 15, 4, 5, 0, time.UTC)

func grantedWaiver(t *testing.T, reason, author string) domain.Waiver {
	t.Helper()
	w, err := domain.NewWaiver("item-1", "heysusan/susan", "export-csv", "scope", reason, author, 30, grantDay)
	if err != nil {
		t.Fatalf("NewWaiver: %v", err)
	}
	return w
}

func TestWaiverRules(t *testing.T) {
	t.Run("waiver granted for 30 days expires on 2026-12-31", func(t *testing.T) {
		w := grantedWaiver(t, "Fichier généré hors du change", "Grégory")
		if want := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC); !w.Granted.Equal(want) {
			t.Errorf("Granted = %v, want %v", w.Granted, want)
		}
		if want := time.Date(2026, 12, 31, 0, 0, 0, 0, time.UTC); !w.Expires.Equal(want) {
			t.Errorf("Expires = %v, want %v", w.Expires, want)
		}
		if w.Item != "item-1" || w.Project != "heysusan/susan" || w.Change != "export-csv" || w.Gate != "scope" {
			t.Errorf("waiver = %+v, want item-1, heysusan/susan, export-csv, scope", w)
		}
		if w.Reason != "Fichier généré hors du change" || w.Author != "Grégory" {
			t.Errorf("reason, author = %q, %q", w.Reason, w.Author)
		}
	})

	cases := []struct {
		name                 string
		gate, reason, author string
		days                 int
		field                string
	}{
		{"gate not in kebab-case is refused", "Scope_Gate", "r", "a", 30, "gate"},
		{"empty gate is refused", "", "r", "a", 30, "gate"},
		{"reason made of spaces is refused", "scope", "   ", "a", 30, "reason"},
		{"reason of two lines is refused", "scope", "one\ntwo", "a", 30, "reason"},
		{"reason with a carriage return is refused", "scope", "one\rtwo", "a", 30, "reason"},
		{"author made of spaces is refused", "scope", "r", " ", 30, "author"},
		{"author of two lines is refused", "scope", "r", "a\nb", 30, "author"},
		{"duration of 0 days is refused", "scope", "r", "a", 0, "days"},
		{"duration of 31 days is refused", "scope", "r", "a", 31, "days"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			_, err := domain.NewWaiver("item-1", "heysusan/susan", "export-csv", c.gate, c.reason, c.author, c.days, grantDay)
			var invalid *domain.InvalidWaiverError
			if !errors.As(err, &invalid) {
				t.Fatalf("err = %v, want *InvalidWaiverError", err)
			}
			if invalid.Field != c.field {
				t.Errorf("Field = %q, want %q", invalid.Field, c.field)
			}
		})
	}
}

func TestWaiverRegistryLine(t *testing.T) {
	t.Run("line of a run of a waived change", func(t *testing.T) {
		got := grantedWaiver(t, "Fichier généré hors du change", "Grégory").RegistryLine()
		want := `- {change: export-csv, gate: scope, reason: "Fichier généré hors du change", author: "Grégory", granted: 2026-12-01, expires: 2026-12-31}`
		if got != want {
			t.Errorf("RegistryLine() =\n%s\nwant\n%s", got, want)
		}
	})

	t.Run("reason and author with quote and backslash match the pattern of flow.sh waived", func(t *testing.T) {
		got := grantedWaiver(t, `a "quoted" C:\path`, `O"Brien\`).RegistryLine()
		want := `- {change: export-csv, gate: scope, reason: "a \"quoted\" C:\\path", author: "O\"Brien\\", granted: 2026-12-01, expires: 2026-12-31}`
		if got != want {
			t.Errorf("RegistryLine() =\n%s\nwant\n%s", got, want)
		}
		// The extended regular expression of flow.sh waived (task 1.1), with C = export-csv and G = scope.
		pattern := regexp.MustCompile(`^- \{change: export-csv, gate: scope, reason: ".*", author: "(.*)", granted: [0-9-]{10}, expires: ([0-9]{4}-[0-9]{2}-[0-9]{2})\}$`)
		m := pattern.FindStringSubmatch(got)
		if m == nil {
			t.Fatalf("%s does not match %s", got, pattern)
		}
		if m[2] != "2026-12-31" {
			t.Errorf("expires captured = %q, want 2026-12-31", m[2])
		}
	})
}

func TestWaiverValid(t *testing.T) {
	w := grantedWaiver(t, "Fichier généré hors du change", "Grégory")
	cases := []struct {
		name string
		now  time.Time
		want bool
	}{
		{"valid on its grant day", time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC), true},
		{"valid on its expiry day", time.Date(2026, 12, 31, 23, 59, 0, 0, time.UTC), true},
		{"not valid the day after its expiry", time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC), false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := w.Valid(c.now); got != c.want {
				t.Errorf("Valid(%v) = %v, want %v", c.now, got, c.want)
			}
		})
	}
}
