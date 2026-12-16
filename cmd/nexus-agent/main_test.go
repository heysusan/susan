package main

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/gplanchat/susan/internal/agent/application"
	"github.com/gplanchat/susan/internal/agent/domain"
	"github.com/gplanchat/susan/internal/agent/infrastructure/awfexec"
	"github.com/gplanchat/susan/internal/agent/infrastructure/workspacepush"
)

// Spec run-agent : nexus-agent sort avec le code d'awf, en échec pour un signal, et avec un code propre quand le run n'a
// pas pu être mené (« Collecteur absent »).
func TestTheExitCodeIsThatOfAwfOrNamesWhatKeptTheRunFromStarting(t *testing.T) {
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	cause := errors.New("cause")
	for name, c := range map[string]struct {
		result domain.Result
		err    error
		want   int
	}{
		"run réussi":              {domain.Result{}, nil, 0},
		"awf en échec":            {domain.Result{ExitCode: 3}, nil, 3},
		"tué par un signal":       {domain.Result{ExitCode: -1, Signal: "SIGKILL"}, nil, 1},
		"annulé":                  {domain.Result{Cancelled: true}, nil, 1},
		"destinataire absent":     {domain.Result{ExitCode: -1}, &application.RecipientAbsent{Cause: cause}, exitNoRecipient},
		"destinataire refusé":     {domain.Result{ExitCode: -1, Signal: "SIGTERM"}, &application.RecipientRefused{Cause: cause}, exitRefused},
		"awf introuvable":         {domain.Result{ExitCode: -1}, &application.LaunchFailed{Cause: cause}, exitLaunch},
		"restauration impossible": {domain.Result{ExitCode: application.ExitRestore}, &application.RestoreFailed{Cause: cause}, 73},
	} {
		if got := exitCode(log, c.result, c.err); got != c.want {
			t.Errorf("%s : code %d, attendu %d", name, got, c.want)
		}
	}
}

// Spec run-agent « Sortie d'une étape en échec » : les valeurs masquées sont le jeton du run, la clé du modèle, le contenu
// des fichiers d'identifiants de l'agent et les valeurs des entrées.
func TestTheSecretsOfTheRunAreTheValuesTheAgentKnows(t *testing.T) {
	creds := t.TempDir()
	if err := os.WriteFile(filepath.Join(creds, "anthropic-api-key"), []byte("sk-file-0123456789\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	settings := Settings{Token: "jeton-du-run", CredentialsDir: creds, Inputs: []awfexec.Input{{Name: "ticket", Value: "SECRET-INPUT"}}}
	got := secretsOf(settings, func(name string) string {
		switch name {
		case "ANTHROPIC_API_KEY":
			return "sk-env-0123456789"
		case "CLAUDE_CODE_OAUTH_TOKEN":
			return "sk-oauth-0123456789"
		}
		return ""
	})
	for _, want := range []string{"jeton-du-run", "sk-env-0123456789", "sk-oauth-0123456789", "sk-file-0123456789", "SECRET-INPUT"} {
		if !slices.Contains(got, want) {
			t.Errorf("%q n'est pas masqué : %v", want, got)
		}
	}
}

func TestThePushIsAskedOnlyWithAPushDirectory(t *testing.T) {
	if pusherOf(Settings{}) != nil {
		t.Error("un run sans dépôt demande un push")
	}
	if pusherOf(Settings{PushDir: "/state/work/.git"}) == nil {
		t.Error("un run avec dépôt ne demande pas de push")
	}
}

// Spec branch-merge "Push report forged on the agent channel": the agent of a verification asks for no push, only the
// push container reports it; any other workflow keeps asking the workspace for the push.
func TestNoPusherForAVerification(t *testing.T) {
	if p := pusherOf(Settings{Workflow: "merge-change", PushDir: "/state/work/.git"}); p != nil {
		t.Errorf("the agent of a merge-change run asks for a push: %#v", p)
	}
	if _, ok := pusherOf(Settings{Workflow: "flow-apply", PushDir: "/state/work/.git"}).(workspacepush.Files); !ok {
		t.Error("the agent of a flow-apply run does not ask the workspace for the push")
	}
}

// Spec run-agent « Answer under the input the question names » : à la reprise, l'input nommé par la question reçoit la
// valeur de l'input reponse_<n> de plus haut rang ; sans input nommé, les inputs passent tels quels.
func TestLaunchAddsAnswerInput(t *testing.T) {
	for name, c := range map[string]struct {
		answerInput string
		inputs      []awfexec.Input
		want        []string
	}{
		"Review decision: reponse_1=revise gives also egm_decision=revise": {
			"egm_decision", []awfexec.Input{{Name: "reponse_1", Value: "revise"}},
			[]string{"--input", "reponse_1=revise", "--input", "egm_decision=revise"},
		},
		"reponse_1 and reponse_2 take reponse_2": {
			"egm_decision", []awfexec.Input{{Name: "reponse_1", Value: "proceed"}, {Name: "reponse_2", Value: "abandon"}},
			[]string{"--input", "reponse_1=proceed", "--input", "reponse_2=abandon", "--input", "egm_decision=abandon"},
		},
		"reponse_2 and reponse_10 take reponse_10 (numeric rank)": {
			"egm_decision", []awfexec.Input{{Name: "reponse_10", Value: "revise"}, {Name: "reponse_2", Value: "proceed"}},
			[]string{"--input", "reponse_10=revise", "--input", "reponse_2=proceed", "--input", "egm_decision=revise"},
		},
		"Question without input: inputs unchanged": {
			"", []awfexec.Input{{Name: "reponse_2", Value: "B"}},
			[]string{"--input", "reponse_2=B"},
		},
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			argsFile, binary := filepath.Join(dir, "args"), filepath.Join(dir, "awf")
			script := "#!/usr/bin/env bash\nprintf '%s\\n' \"$@\" > " + argsFile + "\n"
			if err := os.WriteFile(binary, []byte(script), 0o755); err != nil {
				t.Fatal(err)
			}
			l := launcher{binary: binary, spec: awfexec.Spec{Workflow: "openspec-tdd/flow-review", Inputs: c.inputs, Dir: dir}}
			process, err := l.Start(context.Background(), &application.Resumption{Execution: "exec-1", From: "check", AnswerInput: c.answerInput})
			if err != nil {
				t.Fatalf("start: %v", err)
			}
			process.Wait()
			raw, err := os.ReadFile(argsFile)
			if err != nil {
				t.Fatal(err)
			}
			want := append([]string{"resume", "exec-1", "--from", "check"}, c.want...)
			if got := strings.Fields(string(raw)); !slices.Equal(got, want) {
				t.Errorf("arguments %v, attendu %v", got, want)
			}
		})
	}
}

// La preuve d'un run en échec se lit dans le clone (NEXUS_AGENT_WORKDIR) et dans le dossier de Claude Code :
// CLAUDE_CONFIG_DIR, à défaut le dossier .claude de HOME.
func TestTheEvidenceIsReadInTheCloneAndTheFolderOfClaudeCode(t *testing.T) {
	env := map[string]string{"HOME": "/state"}
	getenv := func(k string) string { return env[k] }
	if got := evidenceOf(Settings{WorkDir: "/workspace"}, getenv); got.WorkDir != "/workspace" || got.ClaudeDir != "/state/.claude" {
		t.Errorf("evidenceOf = %+v", got)
	}
	env["CLAUDE_CONFIG_DIR"] = "/cfg"
	if got := evidenceOf(Settings{}, getenv); got.ClaudeDir != "/cfg" {
		t.Errorf("evidenceOf avec CLAUDE_CONFIG_DIR = %+v", got)
	}
}

// Requirement « Questions of the openspec-tdd pack filed as requests »: at the resumption, the agent reads in the state file
// the input that receives the answer, so the configuration of the agent names a reader of the states directory.
func TestTheAgentReadsTheAnswerInputInTheStatesDirectory(t *testing.T) {
	cfg := agentConfig(slog.New(slog.NewTextHandler(io.Discard, nil)), Settings{StatesDir: "/state/awf"})
	if cfg.AnswerInputs == nil {
		t.Fatal("AnswerInputs = nil: a resumed run gets reponse_<n> without the input the pack reads")
	}
	if cfg.States == nil {
		t.Fatal("States = nil")
	}
}
