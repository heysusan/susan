package application

import "sync"

// outbox garde en mémoire les messages non acquittés, dans l'ordre, jusqu'à une taille bornée, et leur donne leur numéro.
// Quand une coupure dure plus que la file, les plus anciens sont abandonnés : l'agent les déclare perdus au destinataire.
// Avec un collecteur dans le pod, la coupure est celle d'une socket locale et la file ne déborde pas ; sans collecteur,
// c'est la limite acceptée de cette configuration.
type outbox struct {
	mu    sync.Mutex
	items []Message
	limit int
	last  uint64 // dernier numéro donné
	acked uint64
	wake  chan struct{}
}

func newOutbox(limit int) *outbox { return &outbox{limit: limit, wake: make(chan struct{}, 1)} }

func (o *outbox) signal() {
	select {
	case o.wake <- struct{}{}:
	default:
	}
}

// add donne au message le numéro suivant et le garde. Il rend ce numéro.
func (o *outbox) add(m Message) uint64 {
	o.mu.Lock()
	o.last++
	m.Seq = o.last
	o.items = append(o.items, m)
	if len(o.items) > o.limit {
		o.items = o.items[len(o.items)-o.limit:]
	}
	seq := o.last
	o.mu.Unlock()
	o.signal()
	return seq
}

// after rend les messages de numéro supérieur à seq que la file détient encore.
func (o *outbox) after(seq uint64) []Message {
	o.mu.Lock()
	defer o.mu.Unlock()
	var out []Message
	for _, m := range o.items {
		if m.Seq > seq {
			out = append(out, m)
		}
	}
	return out
}

func (o *outbox) ack(seq uint64) {
	o.mu.Lock()
	if seq > o.acked {
		o.acked = seq
	}
	kept := o.items[:0]
	for _, m := range o.items {
		if m.Seq > o.acked {
			kept = append(kept, m)
		}
	}
	o.items = kept
	o.mu.Unlock()
	o.signal()
}

func (o *outbox) lastAcked() uint64 {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.acked
}
