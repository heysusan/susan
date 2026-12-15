package main

import (
	"bytes"
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/gplanchat/susan/internal/agent/domain"
)

// contract3Args are the options that the ask command of pack openspec-tdd receives (design, contract 3).
func contract3Args(question string) []string {
	return []string{
		"--run", "run-1",
		"--kind", "decision",
		"--question", question,
		"--options", "proceed,revise,abandon",
		"--recommended", "revise",
		"--resume-step", "check",
		"--input", "egm_decision",
	}
}

func runAsk(t *testing.T, args []string) (code int, stdout, stderr string) {
	t.Helper()
	var out, errOut bytes.Buffer
	code = askCommand(args, &out, &errOut)
	return code, out.String(), errOut.String()
}

// decodeLine returns the awf_request object of the single line printed on stdout.
func decodeLine(t *testing.T, stdout string) map[string]any {
	t.Helper()
	if !strings.HasSuffix(stdout, "\n") || strings.Count(stdout, "\n") != 1 {
		t.Fatalf("stdout = %q, want one line ending with a newline", stdout)
	}
	var wrapper struct {
		Request map[string]any `json:"awf_request"`
	}
	if err := json.Unmarshal([]byte(stdout), &wrapper); err != nil {
		t.Fatalf("stdout %q is not valid JSON: %v", stdout, err)
	}
	if wrapper.Request == nil {
		t.Fatalf("stdout %q has no awf_request object", stdout)
	}
	return wrapper.Request
}

// Spec run-agent, scenario "Blockers of a review": the step output holds the request line with resume_step and input.
func TestAskPrintsARequestLine(t *testing.T) {
	t.Run("the options of contract 3 give a request line", func(t *testing.T) {
		code, stdout, _ := runAsk(t, contract3Args("Blockers remain. Proceed, revise or abandon?"))
		if code != 0 {
			t.Errorf("exit code = %d, want 0", code)
		}
		r, err := domain.ParseRequest(stdout)
		if err != nil {
			t.Fatalf("ParseRequest(%q): %v", stdout, err)
		}
		if r == nil {
			t.Fatalf("ParseRequest(%q) found no request", stdout)
		}
		if want := []string{"proceed", "revise", "abandon"}; !slices.Equal(r.Options, want) {
			t.Errorf("options = %q, want %q", r.Options, want)
		}
		if r.ResumeStep != "check" {
			t.Errorf("resume_step = %q, want check", r.ResumeStep)
		}
		if r.Kind != "decision" || r.Recommended != "revise" {
			t.Errorf("kind, recommended = %q, %q, want decision, revise", r.Kind, r.Recommended)
		}
		if got := decodeLine(t, stdout)["input"]; got != "egm_decision" {
			t.Errorf("input = %v, want egm_decision", got)
		}
	})

	t.Run("a question holding a quote and a backslash stays valid JSON", func(t *testing.T) {
		question := `Fix "scope" in C:\specs?`
		_, stdout, _ := runAsk(t, contract3Args(question))
		if got := decodeLine(t, stdout)["question"]; got != question {
			t.Errorf("question = %v, want %q", got, question)
		}
	})
}

// Design D3: an unknown option is noted on stderr and the line is still printed, since contract 3 ignores the exit code.
func TestAskUnknownOption(t *testing.T) {
	_, want, _ := runAsk(t, contract3Args("Proceed?"))
	code, stdout, stderr := runAsk(t, append([]string{"--extra", "x"}, contract3Args("Proceed?")...))
	if code != 0 {
		t.Errorf("exit code = %d, want 0", code)
	}
	if !strings.Contains(stderr, "unknown option --extra, ignored") {
		t.Errorf("stderr = %q, want the note on --extra", stderr)
	}
	if stdout == "" || stdout != want {
		t.Errorf("stdout = %q, want the line without --extra %q", stdout, want)
	}
}

// Design D3: a missing --resume-step is noted on stderr; the line is printed and ParseRequest rejects it later.
func TestAskMissingOption(t *testing.T) {
	args := []string{"--kind", "decision", "--question", "Proceed?", "--options", "proceed,revise,abandon", "--input", "egm_decision"}
	code, stdout, stderr := runAsk(t, args)
	if code != 0 {
		t.Errorf("exit code = %d, want 0", code)
	}
	if !strings.Contains(stderr, "missing option --resume-step") {
		t.Errorf("stderr = %q, want missing option --resume-step", stderr)
	}
	decodeLine(t, stdout)
}
