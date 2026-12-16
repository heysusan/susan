// nexus-agent est le conteneur principal du pod d'un run : il lance awf et remet ce qu'il en tire à son destinataire,
// nexus-collector sur la socket du pod ou nexus-operator. Son code de sortie est celui d'awf.
package main

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/gplanchat/susan/internal/agent/application"
	"github.com/gplanchat/susan/internal/agent/domain"
	"github.com/gplanchat/susan/internal/agent/infrastructure/awfexec"
	"github.com/gplanchat/susan/internal/agent/infrastructure/evidence"
	"github.com/gplanchat/susan/internal/agent/infrastructure/recipient"
	"github.com/gplanchat/susan/internal/agent/infrastructure/statewatch"
	"github.com/gplanchat/susan/internal/agent/infrastructure/workspacepush"
	"github.com/gplanchat/susan/internal/agentproto/mtls"
)

const (
	exitUsage       = 64
	exitNoRecipient = 69 // le destinataire n'a pas répondu pendant le délai de démarrage : awf n'a pas été lancé
	exitRefused     = 70 // le destinataire ne peut pas être joint de façon définitive
	exitLaunch      = 71 // awf n'a pas pu démarrer
	exitTLSSettings = 72
	exitRestore     = application.ExitRestore // le fichier d'état du run à reprendre n'a pas pu être restauré : awf n'a pas été lancé
)

var version = "dev"

type launcher struct {
	binary string
	spec   awfexec.Spec
}

func (l launcher) Start(ctx context.Context, resume *application.Resumption) (application.Process, error) {
	spec := l.spec
	if resume != nil {
		spec.ResumeRun, spec.ResumeFrom = resume.Execution, resume.From
		if answer, ok := latestAnswer(spec.Inputs); ok && resume.AnswerInput != "" {
			spec.Inputs = append(slices.Clip(spec.Inputs), awfexec.Input{Name: resume.AnswerInput, Value: answer})
		}
	}
	return awfexec.Start(ctx, l.binary, spec)
}

// latestAnswer gives the value of the reponse_<n> input of highest n.
func latestAnswer(inputs []awfexec.Input) (string, bool) {
	rank, value := -1, ""
	for _, in := range inputs {
		n, err := strconv.Atoi(strings.TrimPrefix(in.Name, "reponse_"))
		if err == nil && strings.HasPrefix(in.Name, "reponse_") && n > rank {
			rank, value = n, in.Value
		}
	}
	return value, rank >= 0
}

func main() { os.Exit(run()) }

func run() int {
	if len(os.Args) > 1 && os.Args[1] == "ask" {
		return askCommand(os.Args[2:], os.Stdout, os.Stderr)
	}
	log := slog.New(slog.NewJSONHandler(os.Stderr, nil))
	settings, err := parse(os.Args[1:], osEnv)
	if err != nil {
		var usage *UsageError
		if errors.As(err, &usage) {
			log.Error("réglage invalide", "variable", usage.Variable) // jamais la valeur : jeton et entrées restent hors des journaux
		}
		return exitUsage
	}
	if err := ensureTempDir(osEnv); err != nil {
		log.Error("le dossier temporaire n'a pas pu être créé", "cause", err) // sans lui le plugin ne démarre pas, awf continue seul
	}
	if err := linkPacks(osEnv); err != nil {
		log.Error("the workflow packs of the image could not be linked: awf run <pack>/<workflow> will not find them", "cause", err)
	}
	to := recipient.Socket(settings.Socket)
	if settings.Endpoint != "" && settings.CertFile == "" {
		to = recipient.OperatorInClear(settings.Endpoint)
		log.Warn("nexus-agent parle à l'opérateur sans collecteur et sans TLS : le flux n'est pas chiffré, le jeton du run l'authentifie ; cette configuration est faite pour le développement local sous Docker Compose")
	} else if settings.Endpoint != "" {
		tlsConfig, err := mtls.LoadTLS(settings.CertFile, settings.KeyFile, settings.CAFile)
		if err != nil {
			log.Error("configuration TLS inutilisable", "cause", err)
			return exitTLSSettings
		}
		to = recipient.Operator(settings.Endpoint, tlsConfig)
		log.Warn("nexus-agent parle à l'opérateur sans collecteur : cette configuration est faite pour le développement local, le conteneur détient l'identité du plan de contrôle")
	}
	if err := declareAskOf(log, settings); err != nil {
		log.Error("the ask command could not be declared in the clone: the questions of the pack are not filed as requests", "cause", err)
	}
	if err := writeWaivers(log, settings); err != nil {
		log.Error("the waiver registry could not be written: awf does not start", "cause", err)
		return exitLaunch
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT)
	defer stop()

	events := statewatch.Watch(ctx, settings.StatesDir, 500*time.Millisecond)
	agent := application.New(agentConfig(log, settings),
		launcher{binary: "awf", spec: awfexec.Spec{Workflow: settings.Workflow, Inputs: settings.Inputs, Dir: settings.WorkDir}}, to, events)
	result, err := agent.Run(ctx)
	return exitCode(log, result, err)
}

// agentConfig is the configuration of the agent for the run: the states directory gives both the state file to watch and
// the input that receives the answer of a resumed run.
func agentConfig(log *slog.Logger, settings Settings) application.Config {
	states := statewatch.Store{Dir: settings.StatesDir}
	return application.Config{RunID: settings.RunID, Token: settings.Token, Version: version, HeartbeatEvery: settings.Heartbeat, Logger: log,
		DrainAfterExit: time.Second, PluginMarker: settings.PluginMarker, ResumeFrom: settings.ResumeFrom,
		States: states, AnswerInputs: states, Suspension: statewatch.Suspension{Dir: settings.StatesDir, Step: settings.SuspendStep},
		Push: pusherOf(settings), Secrets: secretsOf(settings, os.Getenv), Evidence: evidenceOf(settings, os.Getenv)}
}

// pushWait borne l'attente du compte rendu du push : un push bloqué s'arrête de lui-même après une minute sans transfert.
const pushWait = 5 * time.Minute

// mergeWorkflow is the verification run: its push container pushes and reports, never its agent.
const mergeWorkflow = "merge-change"

// pusherOf demande le push à l'espace de travail quand le run a un dépôt ; nil sinon, et nil pour une vérification.
func pusherOf(s Settings) application.Pusher {
	if s.PushDir == "" || s.Workflow == mergeWorkflow {
		return nil
	}
	return workspacepush.Files{Dir: s.PushDir, Wait: pushWait, Every: 500 * time.Millisecond}
}

// evidenceOf lit la preuve d'un run en échec dans le clone et dans le dossier de Claude Code, que CLAUDE_CONFIG_DIR
// déplace.
func evidenceOf(s Settings, getenv func(string) string) evidence.Files {
	claude := getenv("CLAUDE_CONFIG_DIR")
	if claude == "" && getenv("HOME") != "" {
		claude = filepath.Join(getenv("HOME"), ".claude")
	}
	return evidence.Files{WorkDir: s.WorkDir, ClaudeDir: claude}
}

// secretsOf liste les valeurs que l'agent connaît et masque dans la sortie d'une étape en échec : le jeton du run, la clé
// du modèle ou le jeton OAuth de Claude Code, le contenu des fichiers d'identifiants de son conteneur et les valeurs des entrées. Un fichier illisible est
// laissé de côté : il ne peut pas non plus être lu par l'étape.
func secretsOf(s Settings, getenv func(string) string) []string {
	out := []string{s.Token, getenv("ANTHROPIC_API_KEY"), getenv("CLAUDE_CODE_OAUTH_TOKEN")}
	if s.CredentialsDir != "" {
		files, _ := filepath.Glob(filepath.Join(s.CredentialsDir, "*")) // le motif est fixe : Glob n'échoue pas
		for _, f := range files {
			if raw, err := os.ReadFile(f); err == nil { // #nosec G304 -- dossier d'identifiants du conteneur
				out = append(out, strings.TrimSpace(string(raw)))
			}
		}
	}
	for _, in := range s.Inputs {
		out = append(out, in.Value)
	}
	return out
}

// exitCode est le code de sortie du conteneur : celui d'awf, ou un code propre à ce qui a empêché le run.
func exitCode(log *slog.Logger, result domain.Result, err error) int {
	var absent *application.RecipientAbsent
	var refused *application.RecipientRefused
	var launch *application.LaunchFailed
	var restore *application.RestoreFailed
	switch {
	case errors.As(err, &restore):
		return exitRestore
	case errors.As(err, &absent):
		return exitNoRecipient
	case errors.As(err, &refused):
		return exitRefused
	case errors.As(err, &launch):
		log.Error("awf n'a pas pu démarrer", "cause", launch.Cause)
		return exitLaunch
	case result.Succeeded():
		return 0
	case result.ExitCode > 0:
		return result.ExitCode
	}
	return 1 // tué par un signal, ou annulé
}
