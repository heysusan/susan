package application

import (
	"sync"
	"time"
)

// queue garde les messages jusqu'à leur acquittement. Tout message est écrit au journal ; la mémoire ne tient qu'une
// fenêtre des plus anciens messages non acquittés, bornée en nombre et en octets. Ce qui dépasse reste sur le disque et
// se relit quand les acquittements libèrent la fenêtre : au plus une fenêtre de messages attend donc un acquittement.
type queue struct {
	mu          sync.Mutex
	journal     Journal
	window      []Entry     // contigus, du plus ancien non acquitté jusqu'à loaded
	since       []time.Time // heure d'entrée dans la file de chaque message de la fenêtre
	bytes       int
	maxMessages int
	maxBytes    int
	acked       uint64
	loaded      uint64 // dernier numéro entré dans la fenêtre
	last        uint64 // dernier numéro écrit au journal
	pending     int64  // octets des messages non acquittés sur le disque
	limit       int64  // limite du journal ; atteinte, add refuse
	now         func() time.Time
	mark        time.Time // heure du dernier message entré dans la fenêtre
	wake        chan struct{}
}

// backlog est ce qui attend l'acquittement de l'opérateur : le nombre de messages, la place qu'ils occupent sur le disque
// et l'heure d'entrée du plus ancien.
type backlog struct {
	Messages uint64
	Bytes    int64
	Oldest   time.Time
}

// newQueue reprend le journal où il en est : ce qu'il contient encore est à envoyer.
// ponytail: le journal ne garde pas l'heure d'un message. Après un redémarrage, l'âge se compte depuis l'ouverture et
// l'occupation est celle des segments entiers, au plus 4 Mo de trop.
func newQueue(journal Journal, maxMessages, maxBytes int, limit int64, now func() time.Time) *queue {
	acked := max(journal.First()-1, journal.Acked())
	q := &queue{journal: journal, maxMessages: maxMessages, maxBytes: maxBytes, acked: acked, loaded: acked, last: journal.Last(), limit: limit, now: now, mark: now(), wake: make(chan struct{}, 1)}
	if q.last > q.acked {
		q.pending = journal.Size()
	}
	return q
}

func (q *queue) signal() {
	select {
	case q.wake <- struct{}{}:
	default:
	}
}

// fits dit si la fenêtre accepte un message de cette taille. Une fenêtre vide accepte toujours : un message plus gros
// que la limite passe seul.
func (q *queue) fits(size int) bool {
	return len(q.window) == 0 || (len(q.window) < q.maxMessages && q.bytes+size <= q.maxBytes)
}

func (q *queue) hold(e Entry, at time.Time) {
	q.window = append(q.window, e)
	q.since = append(q.since, at)
	q.mark = at
	q.bytes += e.Size
	q.loaded = e.Seq
}

// add écrit le message au journal. Quand il échoue, le message n'est pas dans la file. Il rend JournalFull quand les
// messages non acquittés occupent la limite du journal : aucun message déjà écrit n'est abandonné pour faire de la place.
func (q *queue) add(m Outbound) error {
	q.mu.Lock()
	if q.pending >= q.limit {
		q.mu.Unlock()
		return &JournalFull{}
	}
	e, err := q.journal.Append(m)
	if err == nil {
		q.last = e.Seq
		q.pending += int64(e.Size)
		if q.loaded == e.Seq-1 && q.fits(e.Size) {
			q.hold(e, q.now())
		}
	}
	q.mu.Unlock()
	if err == nil {
		q.signal()
	}
	return err
}

// after rend, dans l'ordre, les messages de la fenêtre de numéro supérieur à seq. Quand l'appelant a tout envoyé de la
// fenêtre, elle se remplit depuis le journal dans la place que les acquittements ont libérée.
func (q *queue) after(seq uint64) ([]Entry, error) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if room := q.maxMessages - len(q.window); seq >= q.loaded && q.loaded < q.last && room > 0 {
		read, err := q.journal.Read(q.loaded, room)
		if err != nil {
			return nil, err
		}
		for _, e := range read {
			if !q.fits(e.Size) {
				break
			}
			q.hold(e, q.mark) // entré après le précédent : son âge est au plus celui-là, l'alerte ne part jamais en retard
		}
	}
	var out []Entry
	for _, e := range q.window {
		if e.Seq > seq {
			out = append(out, e)
		}
	}
	return out, nil
}

// ack libère la fenêtre et le journal jusqu'à seq inclus.
func (q *queue) ack(seq uint64) error {
	q.mu.Lock()
	if seq > q.acked {
		q.acked = seq
	}
	drop := 0
	for drop < len(q.window) && q.window[drop].Seq <= q.acked {
		q.bytes -= q.window[drop].Size
		q.pending -= int64(q.window[drop].Size)
		drop++
	}
	q.window, q.since = q.window[drop:], q.since[drop:]
	if q.loaded < q.acked {
		q.loaded = q.acked
	}
	if q.acked >= q.last {
		q.pending = 0 // tout est acquitté : l'excédent compté à l'ouverture disparaît
	}
	err := q.journal.Ack(q.acked)
	q.mu.Unlock()
	q.signal()
	return err
}

func (q *queue) lastAcked() uint64 {
	q.mu.Lock()
	defer q.mu.Unlock()
	return q.acked
}

// lastSeq rend le dernier numéro écrit au journal.
func (q *queue) lastSeq() uint64 {
	q.mu.Lock()
	defer q.mu.Unlock()
	return q.last
}

// backlog mesure ce qui attend l'acquittement.
func (q *queue) backlog() backlog {
	q.mu.Lock()
	defer q.mu.Unlock()
	b := backlog{Messages: q.last - q.acked, Bytes: q.pending}
	switch {
	case len(q.since) > 0:
		b.Oldest = q.since[0]
	case b.Messages > 0:
		b.Oldest = q.mark // le plus ancien n'est que sur le disque, entré après le dernier de la fenêtre
	}
	return b
}

// rewind reprend l'envoi après seq, à la demande de l'opérateur. Il rend la plage que le journal ne contient plus, à
// déclarer perdue, nil quand il contient tout ce qui suit seq.
func (q *queue) rewind(seq uint64) *LostRange {
	q.mu.Lock()
	defer q.mu.Unlock()
	var lost *LostRange
	if first := q.journal.First(); seq+1 < first {
		lost = &LostRange{First: seq + 1, Last: first - 1}
		seq = first - 1
	}
	if seq > q.last {
		seq = q.last
	}
	q.acked, q.loaded = seq, seq
	q.window, q.since, q.bytes, q.pending = nil, nil, 0, 0
	if q.last > q.acked {
		q.pending = q.journal.Size()
	}
	return lost
}
