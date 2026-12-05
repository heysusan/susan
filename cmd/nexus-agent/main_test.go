package main

import (
	"errors"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/gplanchat/susan/internal/agent/application"
	"github.com/gplanchat/susan/internal/agent/domain"
	"github.com/gplanchat/susan/internal/agent/infrastructure/awfexec"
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
