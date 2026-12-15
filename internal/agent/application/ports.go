// Package application mène un run dans le conteneur principal du pod : nexus-agent y lance awf, lit son fichier d'état et
// remet ce qu'il en tire à son destinataire, nexus-collector sur la socket du pod ou nexus-operator. Les ports sont
// implémentés par infrastructure.
package application

import (
	"context"
	"time"

	"github.com/gplanchat/susan/internal/agent/domain"
)

// Process est le `awf run` en cours.
type Process interface {
	Wait() domain.Result
	// Terminate demande l'arrêt, puis l'impose après grace. Il atteint aussi un processus suspendu.
	Terminate(grace time.Duration)
	// Suspend fige awf et ses processus enfants ; Continue les relance là où ils s'étaient arrêtés.
	Suspend() error
	Continue() error
}

// Resumption désigne la reprise d'un run suspendu : l'exécution d'awf dont le fichier d'état vient d'être restauré, et
// l'étape où elle reprend.
type Resumption struct{ Execution, From, AnswerInput string }

// AnswerInputReader donne l'input que nomme la ligne de demande de la dernière étape terminée d'un fichier d'état.
type AnswerInputReader interface {
	AnswerInput(state []byte) (string, error)
}

// Launcher lance awf : `awf run`, ou `awf resume` quand resume n'est pas nil.
type Launcher interface {
	Start(ctx context.Context, resume *Resumption) (Process, error)
}

// StateFile est le fichier d'état d'un run suspendu. L'agent en donne le chemin et le contenu : nexus-collector, dans le
// même pod, n'en reçoit que la référence et le lit à l'envoi ; nexus-operator en reçoit le contenu.
type StateFile struct {
	ExecutionID string
	Path        string
	Content     []byte
}

// Suspension lit, à la fin d'awf, le fichier d'état d'un run qu'une demande a suspendu. Elle rend false quand le run ne
// s'est pas arrêté sur l'état de suspension.
type Suspension interface {
	Capture() (file StateFile, suspended bool, err error)
}

// StateStore restaure dans le stockage d'awf le fichier d'état d'un run à reprendre, et rend l'identifiant d'exécution
// qu'il porte.
type StateStore interface {
	Restore(state []byte) (execution string, err error)
}

// RestoredState est le fichier d'état que le destinataire rend pour une reprise. Valid est faux quand son contenu n'a
// pas la taille ou l'empreinte annoncées.
type RestoredState struct {
	Content []byte
	Valid   bool
}

// Hello ouvre un flux vers le destinataire ; ResumeAfterSeq est le dernier message qu'il a acquitté.
type Hello struct {
	RunID          string
	Token          string
	AgentVersion   string
	AwfVersion     string
	ResumeAfterSeq uint64
}

// LostRange est une plage de numéros que l'agent ne peut plus renvoyer : sa file les a abandonnés, faute de place.
type LostRange struct{ First, Last uint64 }

// Message est ce que l'agent envoie à son destinataire : un seul champ de contenu est renseigné. Seq est le numéro du
// message dans la séquence de l'agent, zéro pour Hello, Heartbeat et Lost, qui ne s'acquittent pas.
type Message struct {
	Seq       uint64
	Hello     *Hello
	Heartbeat *time.Time
	Lost      *LostRange
	Event     *domain.StepEvent // changement d'étape lu dans le fichier d'état
	Request   *domain.Request   // demande lue sur la sortie d'une étape terminée
	State     *StateFile        // fichier d'état d'un run qu'une demande a suspendu
	Usage     *UsageReport      // jetons d'une étape, rapportés hors d'un événement d'étape (nexus.report)
	Result    *domain.Result

	PluginAbsent bool // nexus-plugin n'a pas démarré : awf poursuit le run sans lui
	StateQuery   bool // demande le fichier d'état du run à reprendre ; sans numéro

	DeliveryQuery bool // demande si l'opérateur a acquitté tout ce que l'agent a remis ; sans numéro
}

// UsageReport porte les jetons d'une étape sans événement d'étape : c'est ce que remet l'opération report du plugin.
type UsageReport struct {
	Step  string
	Usage domain.Usage
}

// Inbound est un message du destinataire : un acquittement jusqu'à Ack inclus, une demande de renvoi des messages qui
// suivent Resend, une annulation, le fichier d'état demandé pour une reprise, ou la pause et la relance que
// nexus-collector demande quand son journal se remplit puis se vide.
type Inbound struct {
	Ack    *uint64
	Resend *uint64
	Cancel bool
	Pause  bool
	Resume bool
	State  *RestoredState
	// Delivered répond à DeliveryQuery : vrai quand l'opérateur a tout acquitté. nexus-collector répond d'abord faux
	// quand son journal attend encore, puis vrai dès qu'il est livré.
	Delivered *bool
}

// Session est un flux ouvert vers le destinataire. Send et Receive échouent quand il tombe.
type Session interface {
	Send(Message) error
	Receive() (Inbound, error)
	Close() error
}

// Recipient ouvre un flux vers le destinataire des messages du run : nexus-collector ou nexus-operator. Une erreur
// RecipientRefused est définitive.
type Recipient interface {
	Connect(ctx context.Context) (Session, error)
}

// Pusher pousse la branche courante du clone à la fin d'awf et rend son compte rendu. Il ne rend pas d'erreur : un push qui
// échoue, ou un espace de travail qui ne répond pas, est un compte rendu PushFailed qui le dit.
type Pusher interface {
	Push(ctx context.Context) domain.Push
}

// Evidence rassemble, à la fin d'un run en échec, ce que le pod perdra avec lui : les rapports d'awf et le dernier message
// du modèle. Le texte rendu est brut : l'agent le borne et le masque avant de le remettre. Vide : rien à remettre.
type Evidence interface {
	Collect() string
}
