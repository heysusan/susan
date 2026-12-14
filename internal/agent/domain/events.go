package domain

import (
	"strings"
	"time"
)

// StepStatus est l'état d'une étape tel que l'agent le rapporte.
type StepStatus string

const (
	StepRunning   StepStatus = "running"
	StepCompleted StepStatus = "completed"
	StepFailed    StepStatus = "failed"
)

// Usage est la consommation d'un appel d'agent. BreakdownKnown reste faux quand la source ne donne qu'un total.
type Usage struct {
	Provider, Model                        string
	TotalTokens                            uint64
	BreakdownKnown                         bool
	InputTokens, OutputTokens, CacheTokens uint64
}

// Step est une étape terminée, lue dans le fichier d'état.
type Step struct {
	Name                                  string
	Status                                StepStatus
	StartedAt, CompletedAt                time.Time
	TokensUsed, TokensInput, TokensOutput uint64
	Model                                 string // modèle de l'étape d'agent, vide quand awf ne le donne pas (avant v0.13.2-susan.1)
	Output                                string // lue pour y chercher une demande (ParseRequest)
	Stderr                                string // avec Output, la sortie d'une étape en échec ; vide pour une autre étape
}

// Snapshot est un fichier d'état d'AWF à un instant : un run, ou un sous-workflow (Child). Key l'identifie.
type Snapshot struct {
	Key       string
	Workflow  string
	Child     bool
	Parent    string // ParentRunID du fichier d'état : l'exécution qui a appelé celle-ci comme sous-workflow
	Running   bool
	Current   string
	StartedAt time.Time
	Steps     []Step // dans l'ordre d'exécution
}

// StepEvent est un changement d'état d'étape. Il ne porte jamais la commande de l'étape. Pour une étape en échec, Stdout et
// Stderr portent sa sortie brute, que l'agent réduit en FailureOutput (bornée, masquée) avant de rien remettre.
type StepEvent struct {
	Seq                    uint64
	Step                   string
	Status                 StepStatus
	StartedAt, CompletedAt time.Time
	Usage                  *Usage
	Request                *Request // demande écrite sur la sortie de l'étape qui vient de finir
	RequestErr             error    // ligne awf_request mal formée
	Execution, ParentRun   string   // exécution AWF de l'étape et celle qui l'a appelée, vide hors sous-workflow
	Stdout, Stderr         string   // sortie brute d'une étape en échec, jamais remise telle quelle
	FailureOutput          string   // fin de la sortie d'une étape en échec, bornée et masquée : seule celle-ci est remise
}

// Memory retient ce que Diff a déjà rapporté : le statut le plus récent de chaque étape de chaque fichier.
type Memory struct{ seen map[string]StepStatus }

func NewMemory() *Memory { return &Memory{seen: map[string]StepStatus{}} }

// Diff rend les événements que cur ajoute à ce que memory a déjà vu, dans l'ordre d'exécution, sans numéro de séquence.
func Diff(memory *Memory, cur Snapshot) []StepEvent {
	var events []StepEvent
	emit := func(name string, status StepStatus, started, completed time.Time, usage *Usage, output, stderr string) {
		key := cur.Key + "\x00" + name
		if memory.seen[key] == status {
			return
		}
		memory.seen[key] = status
		if cur.Child {
			name = cur.Workflow + "/" + name
		}
		ev := StepEvent{Step: name, Status: status, StartedAt: started, CompletedAt: completed, Usage: usage, Execution: cur.Key, ParentRun: cur.Parent}
		if status != StepRunning {
			ev.Request, ev.RequestErr = ParseRequest(output)
		}
		if status == StepFailed && ev.Request == nil { // une étape qui pose une question suspend le run, elle n'échoue pas
			ev.Stdout, ev.Stderr = output, stderr
		}
		events = append(events, ev)
	}
	last := cur.StartedAt
	recorded := map[string]bool{}
	for _, s := range cur.Steps {
		recorded[s.Name] = true
		emit(s.Name, s.Status, s.StartedAt, s.CompletedAt, usageOf(s), s.Output, s.Stderr)
		last = s.CompletedAt
	}
	// AWF n'enregistre une étape qu'à sa fin : celle en cours n'est nommée que par Current.
	// ponytail: son début est pris à la fin de l'étape précédente, AWF ne l'enregistre pas.
	if cur.Running && cur.Current != "" && !recorded[cur.Current] {
		emit(cur.Current, StepRunning, last, time.Time{}, nil, "", "")
	}
	return events
}

func usageOf(s Step) *Usage {
	if s.TokensUsed == 0 && s.TokensInput == 0 && s.TokensOutput == 0 {
		return nil
	}
	known := s.TokensInput > 0 && s.TokensOutput > 0
	u := &Usage{TotalTokens: s.TokensUsed, BreakdownKnown: known, Model: s.Model}
	if strings.HasPrefix(s.Model, "claude-") {
		u.Provider = "anthropic"
	}
	if known {
		u.InputTokens, u.OutputTokens = s.TokensInput, s.TokensOutput
	}
	return u
}
