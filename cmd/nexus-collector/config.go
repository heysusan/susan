package main

import (
	"os"
	"path/filepath"
	"time"
)

// UsageError signale un réglage manquant ou mal formé. Le nom de la variable est dans Variable : le message reste
// stable et ne répète jamais une valeur (le jeton du run).
type UsageError struct {
	Variable string
	Err      error
}

func (e *UsageError) Unwrap() error { return e.Err }

func (e *UsageError) Error() string {
	return "un réglage obligatoire du collecteur manque ou est mal formé"
}

// Settings est la configuration du collecteur : tout vient de l'environnement du pod.
type Settings struct {
	RunID, Token, Endpoint    string
	CertFile, KeyFile, CAFile string
	Socket                    string // NEXUS_COLLECTOR_SOCKET : socket Unix où nexus-agent et nexus-plugin remettent leurs messages
	JournalDir                string // NEXUS_COLLECTOR_JOURNAL_DIR : dossier du journal des messages non acquittés, sur le volume du run
	StatesDir                 string // NEXUS_COLLECTOR_STATES_DIR : dossier d'état d'awf, lu au moment d'envoyer le fichier d'un run suspendu
	Heartbeat                 time.Duration
	Drain                     bool          // option --drain : livrer le journal d'un pod terminé, sans socket ni battement, puis sortir
	DrainMax                  time.Duration // NEXUS_COLLECTOR_DRAIN_MAX : durée maximale du rattrapage, 24 h par défaut
}

func parse(args []string, getenv func(string) string) (Settings, error) {
	s := Settings{
		RunID: getenv("NEXUS_COLLECTOR_RUN_ID"), Token: getenv("NEXUS_COLLECTOR_TOKEN"), Endpoint: getenv("NEXUS_COLLECTOR_ENDPOINT"),
		CertFile: getenv("NEXUS_COLLECTOR_TLS_CERT"), KeyFile: getenv("NEXUS_COLLECTOR_TLS_KEY"), CAFile: getenv("NEXUS_COLLECTOR_TLS_CA"),
		Socket: getenv("NEXUS_COLLECTOR_SOCKET"), JournalDir: getenv("NEXUS_COLLECTOR_JOURNAL_DIR"), StatesDir: getenv("NEXUS_COLLECTOR_STATES_DIR"),
	}
	s.Heartbeat = 10 * time.Second
	if raw := getenv("NEXUS_COLLECTOR_HEARTBEAT"); raw != "" {
		every, err := time.ParseDuration(raw)
		if err != nil || every <= 0 {
			return Settings{}, &UsageError{Variable: "NEXUS_COLLECTOR_HEARTBEAT", Err: err}
		}
		s.Heartbeat = every
	}
	s.DrainMax = 24 * time.Hour
	if raw := getenv("NEXUS_COLLECTOR_DRAIN_MAX"); raw != "" {
		limit, err := time.ParseDuration(raw)
		if err != nil || limit <= 0 {
			return Settings{}, &UsageError{Variable: "NEXUS_COLLECTOR_DRAIN_MAX", Err: err}
		}
		s.DrainMax = limit
	}
	for _, arg := range args {
		if arg != "--drain" {
			return Settings{}, &UsageError{Variable: "--drain"} // la seule option connue ; l'argument reçu n'est pas répété
		}
		s.Drain = true
	}
	for _, required := range []struct{ name, value string }{
		{"NEXUS_COLLECTOR_RUN_ID", s.RunID}, {"NEXUS_COLLECTOR_TOKEN", s.Token}, {"NEXUS_COLLECTOR_ENDPOINT", s.Endpoint},
		{"NEXUS_COLLECTOR_TLS_CERT", s.CertFile}, {"NEXUS_COLLECTOR_TLS_KEY", s.KeyFile}, {"NEXUS_COLLECTOR_TLS_CA", s.CAFile},
		{"NEXUS_COLLECTOR_JOURNAL_DIR", s.JournalDir},
	} {
		if required.value == "" {
			return Settings{}, &UsageError{Variable: required.name}
		}
	}
	if s.Socket == "" && !s.Drain { // le rattrapage n'ouvre pas de socket
		return Settings{}, &UsageError{Variable: "NEXUS_COLLECTOR_SOCKET"}
	}
	if s.StatesDir == "" {
		base := getenv("XDG_DATA_HOME")
		if base == "" {
			base = filepath.Join(getenv("HOME"), ".local", "share")
		}
		s.StatesDir = filepath.Join(base, "awf", "states")
	}
	return s, nil
}

func osEnv(key string) string { return os.Getenv(key) }
