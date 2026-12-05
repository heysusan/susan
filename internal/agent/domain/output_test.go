package domain_test

import (
	"fmt"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/gplanchat/susan/internal/agent/domain"
)

func TestTheOutputOfAFailedStepKeepsItsLastFortyLines(t *testing.T) {
	var out strings.Builder
	for i := 1; i <= 200; i++ {
		fmt.Fprintf(&out, "line %d\n", i)
	}
	got := domain.FailureOutput(out.String(), "boom\n", nil)
	lines := strings.Split(strings.TrimRight(got, "\n"), "\n")
	if len(lines) != domain.MaxOutputLines || lines[0] != "line 162" || lines[len(lines)-1] != "boom" {
		t.Fatalf("%d lines, from %q to %q", len(lines), lines[0], lines[len(lines)-1])
	}
}

func TestTheOutputOfAFailedStepKeepsItsLastBytesOnACharacterBoundary(t *testing.T) {
	got := domain.FailureOutput(strings.Repeat("é", 5000), "", nil)
	if len(got) > domain.MaxOutputBytes || !utf8.ValidString(got) || !strings.HasSuffix(got, "é") {
		t.Fatalf("%d bytes, valid %v", len(got), utf8.ValidString(got))
	}
}

func TestTheOutputOfAFailedStepIsValidUTF8(t *testing.T) {
	if got := domain.FailureOutput("a\xffb", "", nil); !utf8.ValidString(got) {
		t.Fatalf("%q is not valid UTF-8", got)
	}
}

// The secrets are masked before the cut: a secret across the boundary does not leak in part.
func TestTheOutputOfAFailedStepMasksTheSecretsBeforeTheCut(t *testing.T) {
	secret := "tok-0123456789abcdef"
	stdout := secret[:4] + strings.Repeat("x", domain.MaxOutputBytes-12) + secret + " and " + secret + "\n"
	got := domain.FailureOutput(stdout, "key "+secret+"\n", []string{secret})
	if strings.Contains(got, "0123456789") || !strings.Contains(got, "key [masqué]") {
		t.Fatalf("output = %q", got[max(0, len(got)-120):])
	}
}

// A short value would mask ordinary words: values under 8 characters are left as they are.
func TestTheOutputOfAFailedStepLeavesShortValues(t *testing.T) {
	if got := domain.FailureOutput("on main\n", "", []string{"main", ""}); got != "on main\n" {
		t.Fatalf("output = %q", got)
	}
}
