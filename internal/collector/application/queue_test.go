package application

import (
	"errors"
	"testing"
	"time"
)

func step() Outbound { return Outbound{Relayed: &Relayed{Origin: EmitterPlugin, Payload: []byte("m")}} }

func fill(t *testing.T, q *queue, n int) {
	t.Helper()
	for i := 0; i < n; i++ {
		if err := q.add(step()); err != nil {
			t.Fatalf("add: %v", err)
		}
	}
}

// drain envoie tout ce que la file rend et acquitte après chaque lot, comme un opérateur qui répond. Il rend les numéros
// reçus et le plus grand nombre de messages vus en mémoire.
func drain(t *testing.T, q *queue, total uint64) (got []uint64, peak int) {
	t.Helper()
	sent := q.lastAcked()
	for sent < total {
		batch, err := q.after(sent)
		if err != nil || len(batch) == 0 {
			t.Fatalf("after(%d) = %d messages, %v", sent, len(batch), err)
		}
		peak = max(peak, len(q.window))
		for _, e := range batch {
			got = append(got, e.Seq)
			sent = e.Seq
		}
		if err := q.ack(sent); err != nil {
			t.Fatal(err)
		}
	}
	return got, peak
}

func inOrder(t *testing.T, got []uint64, first, last uint64) {
	t.Helper()
	if uint64(len(got)) != last-first+1 {
		t.Fatalf("%d messages reçus, attendu %d", len(got), last-first+1)
	}
	for i, seq := range got {
		if seq != first+uint64(i) {
			t.Fatalf("message %d : numéro %d, attendu %d", i, seq, first+uint64(i))
		}
	}
}

// Scénario « File plus longue que la mémoire » : 1 000 messages au plus sont en mémoire, les autres sont relus du
// journal, et tous arrivent.
func TestAQueueLongerThanTheMemoryKeepsAThousandMessagesAndDeliversThemAll(t *testing.T) {
	journal := &MemJournal{}
	q := newQueue(journal, 1000, 50<<20, 1<<40, time.Now)
	fill(t, q, 1500)
	if len(q.window) != 1000 {
		t.Fatalf("%d messages en mémoire, attendu 1000", len(q.window))
	}

	got, peak := drain(t, q, 1500)

	inOrder(t, got, 1, 1500)
	if peak > 1000 {
		t.Errorf("%d messages en mémoire pendant l'envoi", peak)
	}
	if journal.Reads == 0 {
		t.Error("aucun message n'a été relu du journal")
	}
}

func TestWithoutAcknowledgementTheQueueHandsOutOneWindowOnly(t *testing.T) {
	q := newQueue(&MemJournal{}, 3, 1<<20, 1<<40, time.Now)
	fill(t, q, 5)
	batch, err := q.after(0)
	if err != nil || len(batch) != 3 {
		t.Fatalf("after(0) = %d messages, %v", len(batch), err)
	}
	if more, _ := q.after(3); len(more) != 0 {
		t.Fatalf("%d messages rendus au-delà de la fenêtre sans acquittement", len(more))
	}
	if err := q.ack(1); err != nil {
		t.Fatal(err)
	}
	if more, _ := q.after(3); len(more) != 1 || more[0].Seq != 4 {
		t.Fatalf("après un acquittement : %+v", more)
	}
}

func TestAMessageAddedWhileOlderOnesAreOnDiskOnlyKeepsItsPlace(t *testing.T) {
	q := newQueue(&MemJournal{}, 3, 1<<20, 1<<40, time.Now)
	fill(t, q, 5)
	if err := q.ack(3); err != nil { // la fenêtre est vide, les messages 4 et 5 ne sont que sur le disque
		t.Fatal(err)
	}
	fill(t, q, 1)
	got, _ := drain(t, q, 6)
	inOrder(t, got, 4, 6)
}

func TestTheMemoryWindowIsAlsoBoundedInBytes(t *testing.T) {
	q := newQueue(&MemJournal{EntrySize: 10}, 1000, 50, 1<<40, time.Now)
	fill(t, q, 20)
	if len(q.window) != 5 || q.bytes != 50 {
		t.Fatalf("%d messages et %d octets en mémoire, attendu 5 et 50", len(q.window), q.bytes)
	}
	got, peak := drain(t, q, 20)
	inOrder(t, got, 1, 20)
	if peak > 5 {
		t.Errorf("%d messages en mémoire pendant l'envoi", peak)
	}
}

func TestAMessageLargerThanTheByteLimitGoesThroughAlone(t *testing.T) {
	q := newQueue(&MemJournal{EntrySize: 10}, 1000, 5, 1<<40, time.Now)
	fill(t, q, 3)
	if len(q.window) != 1 {
		t.Fatalf("%d messages en mémoire, attendu 1", len(q.window))
	}
	got, _ := drain(t, q, 3)
	inOrder(t, got, 1, 3)
}

// Scénario « Redémarrage du sidecar » : la file rouverte sur le journal reprend après ce qu'il ne contient plus.
func TestAQueueOpenedOnAJournalResumesAfterWhatItNoLongerHolds(t *testing.T) {
	journal := &MemJournal{}
	before := newQueue(journal, 1000, 1<<20, 1<<40, time.Now)
	fill(t, before, 5)
	if err := before.ack(3); err != nil {
		t.Fatal(err)
	}

	q := newQueue(journal, 1000, 1<<20, 1<<40, time.Now)
	if q.lastAcked() != 3 || q.lastSeq() != 5 {
		t.Fatalf("lastAcked = %d, lastSeq = %d", q.lastAcked(), q.lastSeq())
	}
	got, _ := drain(t, q, 5)
	inOrder(t, got, 4, 5)
}

func TestAMessageTheJournalRefusesIsNotInTheQueue(t *testing.T) {
	refused := errors.New("disque plein")
	q := newQueue(&MemJournal{AppendFail: refused}, 1000, 1<<20, 1<<40, time.Now)
	if err := q.add(step()); !errors.Is(err, refused) {
		t.Fatalf("add = %v", err)
	}
	if len(q.window) != 0 || q.lastSeq() != 0 {
		t.Errorf("le message refusé est dans la file")
	}
}

// ticking est une horloge que le test avance.
type ticking struct{ at time.Time }

func (c *ticking) now() time.Time { return c.at }

func TestTheBacklogCountsOnlyWhatIsNotAcknowledged(t *testing.T) {
	clock := &ticking{at: time.Date(2026, 11, 12, 10, 0, 0, 0, time.UTC)}
	start := clock.at
	q := newQueue(&MemJournal{EntrySize: 10}, 2, 1<<20, 1<<40, clock.now)
	if b := q.backlog(); b.Messages != 0 || b.Bytes != 0 || !b.Oldest.IsZero() {
		t.Fatalf("file vide : %+v", b)
	}
	for i := 0; i < 4; i++ { // un message par minute ; la fenêtre en garde deux
		fill(t, q, 1)
		clock.at = clock.at.Add(time.Minute)
	}
	if b := q.backlog(); b.Messages != 4 || b.Bytes != 40 || !b.Oldest.Equal(start) {
		t.Fatalf("quatre messages en attente : %+v", b)
	}

	if _, err := q.after(0); err != nil {
		t.Fatal(err)
	}
	if err := q.ack(1); err != nil {
		t.Fatal(err)
	}
	if b := q.backlog(); b.Messages != 3 || b.Bytes != 30 || !b.Oldest.Equal(start.Add(time.Minute)) {
		t.Fatalf("après l'acquittement du premier : %+v", b)
	}

	// Les messages 3 et 4, relus du disque, prennent l'heure du dernier message de la fenêtre : jamais plus récents
	// qu'ils ne sont.
	if err := q.ack(2); err != nil {
		t.Fatal(err)
	}
	if _, err := q.after(2); err != nil {
		t.Fatal(err)
	}
	if b := q.backlog(); b.Messages != 2 || b.Bytes != 20 || !b.Oldest.Equal(start.Add(time.Minute)) {
		t.Fatalf("après relecture du disque : %+v", b)
	}
	if err := q.ack(4); err != nil {
		t.Fatal(err)
	}
	if b := q.backlog(); b.Messages != 0 || b.Bytes != 0 || !b.Oldest.IsZero() {
		t.Fatalf("tout acquitté : %+v", b)
	}
}

func TestAReopenedQueueMeasuresWhatTheJournalStillHolds(t *testing.T) {
	journal := &MemJournal{EntrySize: 10}
	before := newQueue(journal, 1000, 1<<20, 1<<40, time.Now)
	fill(t, before, 5)
	if err := before.ack(3); err != nil {
		t.Fatal(err)
	}
	clock := &ticking{at: time.Date(2026, 11, 12, 10, 0, 0, 0, time.UTC)}
	q := newQueue(journal, 1000, 1<<20, 1<<40, clock.now)
	if b := q.backlog(); b.Messages != 2 || b.Bytes != 20 || !b.Oldest.Equal(clock.at) {
		t.Fatalf("file rouverte : %+v", b)
	}
}

// Scénario « Limite atteinte » : le journal plein refuse le message et garde ceux qu'il a déjà écrits.
func TestAFullJournalRefusesTheMessageAndKeepsTheOnesItHolds(t *testing.T) {
	q := newQueue(&MemJournal{EntrySize: 10}, 1000, 1<<20, 30, time.Now)
	fill(t, q, 3)
	var full *JournalFull
	if err := q.add(step()); !errors.As(err, &full) {
		t.Fatalf("add sur un journal plein = %v", err)
	}
	if b := q.backlog(); b.Messages != 3 {
		t.Fatalf("messages gardés : %+v", b)
	}
	if err := q.ack(1); err != nil {
		t.Fatal(err)
	}
	if err := q.add(step()); err != nil {
		t.Fatalf("add après un acquittement = %v", err)
	}
}

// Scénario « Renvoi demandé par l'opérateur » : la file reprend après le numéro demandé, que le journal contient.
func TestRewindResumesAfterANumberTheJournalHolds(t *testing.T) {
	q := newQueue(&MemJournal{}, 1000, 1<<20, 1<<40, time.Now)
	fill(t, q, 5)
	if _, err := q.after(0); err != nil {
		t.Fatal(err)
	}
	if lost := q.rewind(2); lost != nil {
		t.Fatalf("perte déclarée alors que le journal contient tout : %+v", lost)
	}
	got, _ := drain(t, q, 5)
	inOrder(t, got, 3, 5)
}

// Un message que le journal ne contient plus est déclaré perdu ; l'envoi reprend au premier qu'il contient.
func TestRewindDeclaresLostWhatTheJournalNoLongerHolds(t *testing.T) {
	q := newQueue(&MemJournal{}, 1000, 1<<20, 1<<40, time.Now)
	fill(t, q, 5)
	if err := q.ack(3); err != nil { // le journal ne garde plus les messages 1 à 3
		t.Fatal(err)
	}
	lost := q.rewind(1)
	if lost == nil || *lost != (LostRange{First: 2, Last: 3}) {
		t.Fatalf("perte déclarée : %+v, attendu les numéros 2 à 3", lost)
	}
	if b := q.backlog(); b.Messages != 2 {
		t.Fatalf("après la reprise : %+v", b)
	}
	got, _ := drain(t, q, 5)
	inOrder(t, got, 4, 5)
}
