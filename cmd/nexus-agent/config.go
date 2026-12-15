package main

import (
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/gplanchat/susan/internal/agent/infrastructure/awfexec"
)

// UsageError signale un réglage manquant ou mal formé. Le nom de la variable est dans Variable : le message reste
// stable et ne répète jamais une valeur (jeton, entrée de workflow).
type UsageError struct {
	Variable string
	Err      error
}

func (e *UsageError) Unwrap() error { return e.Err }

func (e *UsageError) Error() string {
	if e.Variable == "" {
		return "une entrée du workflow n'a pas la forme nom=valeur"
	}
	return "un réglage de nexus-agent manque ou est mal formé"
}

// Settings est la configuration de nexus-agent : tout vient de l'environnement du conteneur, sauf les entrées du
// workflow. Elles viennent des fichiers du répertoire NEXUS_AGENT_INPUTS_DIR (le Secret monté, un fichier par entrée, qui
// garde les valeurs hors de la spécification du pod) et des options --input nom=valeur, répétables.
//
// Le destinataire des messages se règle d'une des deux façons : NEXUS_AGENT_SOCKET, la socket de nexus-collector dans le
// pod, ou NEXUS_AGENT_ENDPOINT, l'adresse de nexus-operator, avec le jeton du run, et l'identité TLS sur le cluster. Sans
// identité TLS, le flux vers l'opérateur passe en clair : c'est la configuration du moteur docker sous Docker Compose.
type Settings struct {
	RunID                     string
	Socket                    string // NEXUS_AGENT_SOCKET
	Endpoint, Token           string // NEXUS_AGENT_ENDPOINT, NEXUS_AGENT_TOKEN
	CertFile, KeyFile, CAFile string // NEXUS_AGENT_TLS_CERT, NEXUS_AGENT_TLS_KEY, NEXUS_AGENT_TLS_CA
	Workflow, WorkDir         string
	StatesDir                 string
	ResumeFrom                string // NEXUS_AGENT_RESUME_FROM : étape de reprise d'un run suspendu, à la place de NEXUS_AGENT_WORKFLOW ; le fichier d'état vient du destinataire
	SuspendStep               string // NEXUS_AGENT_SUSPEND_STEP : état terminal d'un run suspendu par une demande, « waiting » par défaut
	PushDir                   string // NEXUS_AGENT_PUSH_DIR : dossier .git du clone où l'agent demande le push à la fin d'awf ; vide : run sans dépôt
	CredentialsDir            string // NEXUS_AGENT_CREDENTIALS_DIR : fichiers d'identifiants de l'agent, masqués dans la sortie d'une étape en échec
	PluginMarker              string // NEXUS_AGENT_PLUGIN_MARKER : fichier que nexus-plugin crée en démarrant ; vide : son chargement n'est pas contrôlé
	Heartbeat                 time.Duration
	Inputs                    []awfexec.Input
	Waivers                   string // input nexus.waivers: the waiver registry lines written in the clone, never passed to awf
}

// splitReserved separates the inputs whose name starts with "nexus." from the awf inputs and returns the value of
// nexus.waivers.
func splitReserved(inputs []awfexec.Input) (awf []awfexec.Input, waivers string) {
	for _, in := range inputs {
		switch {
		case in.Name == "nexus.waivers":
			waivers = in.Value // the last one wins, as for any duplicate input name
		case strings.HasPrefix(in.Name, "nexus."):
		default:
			awf = append(awf, in)
		}
	}
	return awf, waivers
}

func parse(args []string, getenv func(string) string) (Settings, error) {
	s := Settings{
		RunID: getenv("NEXUS_AGENT_RUN_ID"), Socket: getenv("NEXUS_AGENT_SOCKET"),
		Endpoint: getenv("NEXUS_AGENT_ENDPOINT"), Token: getenv("NEXUS_AGENT_TOKEN"),
		CertFile: getenv("NEXUS_AGENT_TLS_CERT"), KeyFile: getenv("NEXUS_AGENT_TLS_KEY"), CAFile: getenv("NEXUS_AGENT_TLS_CA"),
		Workflow: getenv("NEXUS_AGENT_WORKFLOW"), WorkDir: getenv("NEXUS_AGENT_WORKDIR"), StatesDir: getenv("NEXUS_AGENT_STATES_DIR"), PluginMarker: getenv("NEXUS_AGENT_PLUGIN_MARKER"), PushDir: getenv("NEXUS_AGENT_PUSH_DIR"), CredentialsDir: getenv("NEXUS_AGENT_CREDENTIALS_DIR"), ResumeFrom: getenv("NEXUS_AGENT_RESUME_FROM"),
	}
	s.Heartbeat = 10 * time.Second
	if raw := getenv("NEXUS_AGENT_HEARTBEAT"); raw != "" {
		every, err := time.ParseDuration(raw)
		if err != nil || every <= 0 {
			return Settings{}, &UsageError{Variable: "NEXUS_AGENT_HEARTBEAT", Err: err}
		}
		s.Heartbeat = every
	}
	if s.SuspendStep = getenv("NEXUS_AGENT_SUSPEND_STEP"); s.SuspendStep == "" {
		s.SuspendStep = "waiting"
	}
	required := []struct{ name, value string }{{"NEXUS_AGENT_RUN_ID", s.RunID}}
	if s.ResumeFrom == "" { // awf lit le workflow d'une reprise dans le fichier d'état ; le nom, quand il est là, sert à trouver son pack
		required = append(required, struct{ name, value string }{"NEXUS_AGENT_WORKFLOW", s.Workflow})
	}
	switch {
	case s.Socket != "" && s.Endpoint != "":
		return Settings{}, &UsageError{Variable: "NEXUS_AGENT_ENDPOINT"} // un seul destinataire
	case s.Socket == "" && s.Endpoint == "":
		return Settings{}, &UsageError{Variable: "NEXUS_AGENT_SOCKET"}
	case s.Endpoint != "":
		required = append(required, struct{ name, value string }{"NEXUS_AGENT_TOKEN", s.Token})
		// L'identité TLS est entière ou absente : absente, le flux passe en clair (moteur docker sous Docker Compose).
		if s.CertFile != "" || s.KeyFile != "" || s.CAFile != "" {
			required = append(required, []struct{ name, value string }{
				{"NEXUS_AGENT_TLS_CERT", s.CertFile}, {"NEXUS_AGENT_TLS_KEY", s.KeyFile}, {"NEXUS_AGENT_TLS_CA", s.CAFile},
			}...)
		}
	}
	for _, r := range required {
		if r.value == "" {
			return Settings{}, &UsageError{Variable: r.name}
		}
	}
	for i := 0; i < len(args); i++ {
		if args[i] != "--input" || i+1 >= len(args) {
			return Settings{}, &UsageError{}
		}
		i++
		name, value, ok := strings.Cut(args[i], "=")
		if !ok || name == "" {
			return Settings{}, &UsageError{}
		}
		s.Inputs = append(s.Inputs, awfexec.Input{Name: name, Value: value})
	}
	if dir := getenv("NEXUS_AGENT_INPUTS_DIR"); dir != "" {
		inputs, err := readInputs(dir)
		if err != nil {
			return Settings{}, &UsageError{Variable: "NEXUS_AGENT_INPUTS_DIR", Err: err}
		}
		s.Inputs = append(inputs, s.Inputs...)
	}
	s.Inputs, s.Waivers = splitReserved(s.Inputs)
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

// readInputs lit un fichier par entrée. Les entrées dont le nom commence par ".." sont les liens internes d'un Secret
// monté (..data et le répertoire daté) : elles ne sont pas des entrées du workflow.
func readInputs(dir string) ([]awfexec.Input, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	var inputs []awfexec.Input
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), "..") || entry.IsDir() {
			continue
		}
		content, err := os.ReadFile(filepath.Join(dir, entry.Name())) // #nosec G304 -- fichier du Secret monté pour ce run
		if err != nil {
			return nil, err
		}
		inputs = append(inputs, awfexec.Input{Name: entry.Name(), Value: string(content)})
	}
	return inputs, nil
}
