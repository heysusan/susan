// Package application est la passerelle du pod d'un run vers l'opérateur : il prend les messages de nexus-agent et de
// nexus-plugin, les garde dans un journal jusqu'à leur acquittement, les relaie, tient le battement de cœur, survit aux
// coupures et transmet l'annulation. Les ports sont implémentés par infrastructure.
package application

import (
	"context"
	"time"
)

// Hello ouvre une connexion ; ResumeAfterSeq est le dernier message acquitté.
type Hello struct {
	RunID          string
	Token          string
	AgentVersion   string
	ResumeAfterSeq uint64
}

// LostRange est une plage de numéros qu'un émetteur ne peut plus renvoyer.
type LostRange struct{ First, Last uint64 }

// Outbound est un message du collecteur vers l'opérateur : un seul champ est renseigné.
type Outbound struct {
	Hello     *Hello
	Lost      *LostRange // messages que le journal ne contient plus, déclarés perdus à la demande de renvoi de l'opérateur
	Heartbeat *time.Time
	Relayed   *Relayed     // message d'un émetteur du pod, relayé sous le numéro du collecteur
	State     *StateUpload // fichier d'état lu à l'envoi, à la place de la référence que le journal garde

	StateQuery bool // demande à l'opérateur le fichier d'état du run à reprendre ; sans numéro
}

// Inbound est un message de l'opérateur : un acquittement jusqu'à Ack inclus (si non nul), une annulation, ou une
// demande de renvoi des messages qui suivent Resend.
type Inbound struct {
	Ack    *uint64
	Cancel bool
	Resend *uint64
	State  *RestoredState // fichier d'état rendu à une demande de reprise
}

// RestoredState est le fichier d'état que l'opérateur rend pour une reprise. Valid est faux quand son contenu n'a pas la
// taille ou l'empreinte annoncées.
type RestoredState struct {
	Content []byte
	Valid   bool
}

// Session est une connexion établie. Send et Receive échouent quand la connexion tombe.
type Session interface {
	Send(Outbound) error
	Receive() (Inbound, error)
	Close() error
}

// Uplink ouvre une connexion vers l'opérateur. Une erreur CertificateError est définitive.
type Uplink interface {
	Connect(ctx context.Context) (Session, error)
}

// Entry est un message du journal : son numéro dans la séquence du collecteur et la place qu'il occupe sur le disque.
type Entry struct {
	Seq     uint64
	Message Outbound
	Size    int
}

// Journal garde sur disque les messages que l'opérateur n'a pas acquittés. Il numérote lui-même, à partir de 1 et sans
// trou. First est le premier numéro qu'il contient encore, Last le dernier écrit.
type Journal interface {
	Append(Outbound) (Entry, error)
	// Read rend, dans l'ordre, au plus limit messages de numéro supérieur à after.
	Read(after uint64, limit int) ([]Entry, error)
	// Ack libère la place des messages jusqu'à seq inclus.
	Ack(seq uint64) error
	First() uint64
	Last() uint64
	// Acked rend le dernier numéro acquitté que le journal a retenu, 0 quand il n'en sait rien.
	Acked() uint64
	// Size rend la place que le journal occupe sur le disque, en octets.
	Size() int64
}

// PodAgent porte à nexus-agent, qui tient awf, ce que le collecteur lui demande : suspendre awf quand le journal se
// remplit, le relancer, et l'arrêter quand l'opérateur annule le run.
type PodAgent interface {
	Pause()
	Resume()
	Cancel()
}
