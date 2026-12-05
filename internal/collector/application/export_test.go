package application

import "sync"

// MemJournal est un journal en mémoire pour les tests : il numérote, garde tout jusqu'à l'acquittement et compte les
// relectures.
type MemJournal struct {
	mu         sync.Mutex
	entries    []Entry
	first      uint64 // premier numéro encore gardé, moins un
	last       uint64
	EntrySize  int   // taille déclarée de chaque message, 1 par défaut
	AppendFail error // ce qu'Append répond au lieu d'écrire
	Reads      int
}

func (j *MemJournal) Append(m Outbound) (Entry, error) {
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.AppendFail != nil {
		return Entry{}, j.AppendFail
	}
	j.last++
	e := Entry{Seq: j.last, Message: m, Size: max(j.EntrySize, 1)}
	j.entries = append(j.entries, e)
	return e, nil
}

func (j *MemJournal) Read(after uint64, limit int) ([]Entry, error) {
	j.mu.Lock()
	defer j.mu.Unlock()
	j.Reads++
	var out []Entry
	for _, e := range j.entries {
		if e.Seq > after && len(out) < limit {
			out = append(out, e)
		}
	}
	return out, nil
}

func (j *MemJournal) Ack(seq uint64) error {
	j.mu.Lock()
	defer j.mu.Unlock()
	for len(j.entries) > 0 && j.entries[0].Seq <= seq {
		j.entries = j.entries[1:]
	}
	if seq > j.first {
		j.first = seq
	}
	return nil
}

func (j *MemJournal) First() uint64 {
	j.mu.Lock()
	defer j.mu.Unlock()
	return j.first + 1
}

func (j *MemJournal) Last() uint64 {
	j.mu.Lock()
	defer j.mu.Unlock()
	return j.last
}

func (j *MemJournal) Size() int64 {
	j.mu.Lock()
	defer j.mu.Unlock()
	return int64(len(j.entries) * max(j.EntrySize, 1))
}

func (j *MemJournal) Acked() uint64 {
	j.mu.Lock()
	defer j.mu.Unlock()
	return j.first
}
