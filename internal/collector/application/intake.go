package application

import (
	"bytes"
	"crypto/sha256"
)

// Emitter nomme un émetteur du pod qui remet ses messages au collecteur.
type Emitter string

const (
	EmitterAgent  Emitter = "agent"
	EmitterPlugin Emitter = "plugin"
)

// Relayed est un message d'un émetteur du pod. Le collecteur ne l'interprète pas : il le numérote dans sa propre
// séquence, l'écrit au journal et le relaie à l'opérateur. Payload est le message du protocole, encodé, avec son
// émetteur d'origine ; Seq est le numéro que lui a donné son émetteur, puis sa place dans le journal quand il part.
type Relayed struct {
	Origin  Emitter
	Seq     uint64
	Lost    *LostRange // le message déclare ces numéros de l'émetteur perdus ; il n'a pas de numéro à lui
	Skip    bool       // le message compte dans la séquence de son émetteur mais n'est pas gardé
	State   *StateRef  // le message est la référence d'un fichier d'état : son contenu se lit à l'envoi
	Result  bool       // le message est le résultat du run : l'opérateur ferme le flux après l'avoir appliqué
	Payload []byte
}

// StateRef désigne le fichier d'état d'un run sans le copier : le journal ne garde que cette référence.
type StateRef struct {
	ExecutionID string
	Path        string
	Size        uint64
	Sum         []byte // SHA-256 du contenu
}

// StateUpload est un fichier d'état lu au moment de l'envoi. Valid est faux quand le fichier lu n'a plus la taille ou
// l'empreinte de sa référence, ou n'a pas pu être lu : Content est alors vide, et l'opérateur reçoit l'écart à la place
// du fichier.
type StateUpload struct {
	Origin      Emitter
	Seq         uint64
	ExecutionID string
	Size        uint64
	Sum         []byte
	Content     []byte
	Valid       bool
}

// StateReader lit un fichier d'état par son chemin. Il rend une erreur pour un fichier absent, illisible ou hors des
// dossiers que le collecteur peut lire.
type StateReader interface {
	Read(path string) ([]byte, error)
}

// upload lit le fichier d'une référence et contrôle sa taille et son empreinte.
func (c *Collector) upload(r Relayed) *StateUpload {
	up := &StateUpload{Origin: r.Origin, Seq: r.Seq, ExecutionID: r.State.ExecutionID, Size: r.State.Size, Sum: r.State.Sum}
	if c.cfg.StateFiles == nil {
		c.cfg.Logger.Error("fichier d'état référencé au journal, aucun lecteur configuré : il n'est pas envoyé", "execution", up.ExecutionID)
		return up
	}
	content, err := c.cfg.StateFiles.Read(r.State.Path)
	if err != nil {
		c.cfg.Logger.Error("fichier d'état illisible au moment de l'envoi : il n'est pas envoyé, la reprise du run n'aura pas son état", "execution", up.ExecutionID, "cause", err)
		return up
	}
	if sum := sha256.Sum256(content); !bytes.Equal(sum[:], up.Sum) { // une autre taille donne une autre empreinte
		c.cfg.Logger.Error("fichier d'état modifié depuis sa référence : il n'est pas envoyé, la reprise du run n'aura pas son état", "execution", up.ExecutionID, "taille_attendue", up.Size, "taille_lue", len(content))
		return up
	}
	up.Content, up.Valid = content, true
	return up
}

// Verdict est ce que le collecteur fait du numéro d'un message, comme l'opérateur le fait des siens.
type Verdict int

const (
	Fresh  Verdict = iota // le numéro suit le dernier reçu : le message est écrit au journal
	Replay                // le numéro est déjà reçu : le message est acquitté sans être récrit
	Gap                   // le numéro est en avance : le message n'est ni écrit ni acquitté
)

// Receipt est la réponse à un message : son verdict et le dernier numéro reçu de son émetteur.
type Receipt struct {
	Verdict Verdict
	Last    uint64
}

// Greet accueille le flux d'un émetteur. Un émetteur que le collecteur ne connaît pas reprend après le dernier numéro
// qu'il dit acquitté.
// Après un redémarrage du sidecar, recover a déjà relu du journal le dernier numéro de chaque émetteur.
func (c *Collector) Greet(origin Emitter, resumeAfter uint64) {
	c.intakeMu.Lock()
	defer c.intakeMu.Unlock()
	if _, known := c.lastOf[origin]; !known {
		c.lastOf[origin] = resumeAfter
	}
}

// Receive prend un message d'un émetteur du pod. Un message nouveau est écrit au journal avant que Receive rende la
// main : l'accusé de réception ne part qu'ensuite. Quand le journal le refuse, le dernier numéro reçu ne bouge pas.
func (c *Collector) Receive(m Relayed) (Receipt, error) {
	c.intakeMu.Lock()
	defer c.intakeMu.Unlock()
	last := c.lastOf[m.Origin]
	next := last
	switch {
	case m.Lost != nil:
		if m.Lost.Last <= last {
			return Receipt{Verdict: Replay, Last: last}, nil
		}
		next = m.Lost.Last
	case m.Seq == 0: // un message sans numéro ne s'acquitte pas, il se garde
	case m.Seq <= last:
		return Receipt{Verdict: Replay, Last: last}, nil
	case m.Seq > last+1:
		return Receipt{Verdict: Gap, Last: last}, nil
	default:
		next = m.Seq
	}
	if !m.Skip {
		if err := c.out.add(Outbound{Relayed: &m}); err != nil {
			return Receipt{Last: last}, err
		}
		c.observe()
	}
	c.lastOf[m.Origin] = next
	return Receipt{Verdict: Fresh, Last: next}, nil
}

// Delivered dit si l'opérateur a acquitté tout ce que le journal a reçu.
func (c *Collector) Delivered() bool { return c.out.backlog().Messages == 0 }

// recover relit du journal le dernier numéro reçu de chaque émetteur du pod : après un redémarrage du sidecar, un message
// déjà écrit reste un rejeu. Un émetteur dont le journal ne garde plus rien reprend au numéro que donne son Hello.
func (c *Collector) recover(journal Journal) {
	for after := journal.First() - 1; ; {
		entries, err := journal.Read(after, recoverBatch)
		if err != nil {
			c.cfg.Logger.Error("journal illisible au démarrage, les émetteurs du pod reprennent au numéro de leur Hello", "cause", err)
			return
		}
		if len(entries) == 0 {
			return
		}
		for _, e := range entries {
			after = e.Seq
			r := e.Message.Relayed
			if r == nil {
				continue
			}
			last := r.Seq
			if r.Lost != nil {
				last = r.Lost.Last
			}
			if last > c.lastOf[r.Origin] {
				c.lastOf[r.Origin] = last
			}
		}
	}
}

// recoverBatch borne les messages lus à la fois au démarrage.
const recoverBatch = 1000
