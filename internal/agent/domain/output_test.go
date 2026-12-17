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

// fill gives n lines that report no failure.
func fill(n int) string {
	var out strings.Builder
	for i := 1; i <= n; i++ {
		fmt.Fprintf(&out, "ok  \tpkg/%d\t0.1s\n", i)
	}
	return out.String()
}

// The failure lines that the tail leaves out are kept ahead of it, within the same bounds: the report of a failed test can
// come long before the end of the output.
func TestTheOutputOfAFailedStepKeepsTheFailureLinesThatTheTailCuts(t *testing.T) {
	stdout := "=== RUN TestA\n--- FAIL: TestA (0.10s)\n    a_test.go:12: want 2, got 3\n" +
		" FAIL  src/a.test.ts > board > moves\nnot ok 3 - merge-change: red test\n" + fill(200)
	got := domain.FailureOutput(stdout, "FAIL\n", nil)
	lines := strings.Split(strings.TrimRight(got, "\n"), "\n")
	want := []string{"--- FAIL: TestA (0.10s)", "    a_test.go:12: want 2, got 3", " FAIL  src/a.test.ts > board > moves", "not ok 3 - merge-change: red test", "[…]"}
	if len(lines) < len(want) || strings.Join(lines[:len(want)], "\n") != strings.Join(want, "\n") {
		t.Fatalf("head = %q", lines[:min(len(lines), len(want))])
	}
	if len(lines) != domain.MaxOutputLines || len(got) > domain.MaxOutputBytes || lines[len(lines)-1] != "FAIL" || lines[len(lines)-2] != "ok  \tpkg/200\t0.1s" {
		t.Fatalf("%d lines, %d bytes, ends with %q", len(lines), len(got), lines[len(lines)-2:])
	}
	if strings.Contains(got, "=== RUN") {
		t.Fatal("a line that reports no failure was kept ahead of the tail")
	}
}

func TestTheOutputOfAFailedStepKeepsAtMostTenFailureLinesAheadOfTheTail(t *testing.T) {
	var head strings.Builder
	for i := 1; i <= 30; i++ {
		fmt.Fprintf(&head, "--- FAIL: Test%d (0.01s)\n", i)
	}
	got := domain.FailureOutput(head.String()+fill(200), "", nil)
	if n := strings.Count(got, "--- FAIL"); n != domain.MaxFailureLines {
		t.Fatalf("%d failure lines kept, want %d", n, domain.MaxFailureLines)
	}
	if lines := strings.Split(strings.TrimRight(got, "\n"), "\n"); len(lines) != domain.MaxOutputLines {
		t.Fatalf("%d lines", len(lines))
	}
}

func TestTheOutputOfAFailedStepStaysWithinItsBytesWithFailureLines(t *testing.T) {
	long := "--- FAIL: TestLong (0.01s)\n    " + strings.Repeat("é", 3000) + "\n"
	got := domain.FailureOutput(long+strings.Repeat("x", 5000)+"\n", "", nil)
	if len(got) > domain.MaxOutputBytes || !utf8.ValidString(got) || !strings.HasPrefix(got, "--- FAIL: TestLong") {
		t.Fatalf("%d bytes, valid %v, starts with %q", len(got), utf8.ValidString(got), got[:min(len(got), 30)])
	}
}

func TestTheOutputOfAFailedStepMasksTheSecretsOfTheFailureLines(t *testing.T) {
	secret := "tok-0123456789abcdef"
	got := domain.FailureOutput("--- FAIL: TestA (0.10s)\n    a_test.go:3: token "+secret+"\n"+fill(100), "", []string{secret})
	if strings.Contains(got, "0123456789") || !strings.Contains(got, "token [masqué]") {
		t.Fatalf("output = %q", got[:min(len(got), 120)])
	}
}

// When the tail holds every failure line, the output is the tail alone.
func TestTheOutputOfAFailedStepAddsNothingWhenTheTailHoldsTheFailures(t *testing.T) {
	got := domain.FailureOutput(fill(100)+"--- FAIL: TestA (0.10s)\n", "FAIL\n", nil)
	if strings.Contains(got, "[…]") || !strings.HasPrefix(got, "ok  \tpkg/63\t") {
		t.Fatalf("output starts with %q", got[:min(len(got), 40)])
	}
}
