package application_test

import (
	"context"
	"crypto/sha256"
	"crypto/x509"
	"errors"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gplanchat/susan/internal/collector/application"
)

func cfg() application.Config {
	return application.Config{RunID: "r1", Token: "jeton", HeartbeatEvery: 10 * time.Millisecond, BackoffMin: 5 * time.Millisecond, BackoffMax: 40 * time.Millisecond, OutboxSize: 100}
}

// running est un collecteur lancé, avec de quoi lui remettre des messages et l'arrêter.
type running struct {
	*application.Collector
	stop context.CancelFunc
	done chan error
}

func start(t *testing.T, c application.Config, uplink application.Uplink, journal application.Journal) *running {
	t.Helper()
	ctx, stop := context.WithCancel(context.Background())
	r := &running{Collector: application.New(c, uplink, journal), stop: stop, done: make(chan error, 1)}
	go func() { r.done <- r.Run(ctx) }()
	t.Cleanup(func() { r.end(t) })
	return r
}

// end arrête le collecteur et rend ce que Run a rendu.
func (r *running) end(t *testing.T) error {
	t.Helper()
	r.stop()
	select {
	case err := <-r.done:
		r.done <- err // un second appel rend la même chose
		return err
	case <-time.After(3 * time.Second):
		t.Fatal("le collecteur ne s'arrête pas")
		return nil
	}
}

func message(seq uint64) application.Relayed {
	return application.Relayed{Origin: application.EmitterPlugin, Seq: seq, Payload: []byte("m")}
}

// give remet au collecteur les messages 1 à n du plugin.
func give(t *testing.T, r *running, from, to uint64) {
	t.Helper()
	for seq := from; seq <= to; seq++ {
		if got, err := r.Receive(message(seq)); err != nil || got.Verdict != application.Fresh {
			t.Fatalf("message %d : %+v, %v", seq, got, err)
		}
	}
}

func eventually(t *testing.T, what string, cond func() bool) {
	t.Helper()
	for deadline := time.Now().Add(3 * time.Second); time.Now().Before(deadline); time.Sleep(5 * time.Millisecond) {
		if cond() {
			return
		}
	}
	t.Fatalf("délai dépassé : %s", what)
}

func relayedSeqs(msgs []application.Outbound) (out []uint64) {
	for _, m := range msgs {
		if m.Relayed != nil {
			out = append(out, m.Relayed.Seq)
		}
	}
	return out
}

func count(msgs []application.Outbound, keep func(application.Outbound) bool) (n int) {
	for _, m := range msgs {
		if keep(m) {
			n++
		}
	}
	return n
}

func inOrder(t *testing.T, got []uint64, first, last uint64) {
	t.Helper()
	if uint64(len(got)) != last-first+1 {
		t.Fatalf("messages relayés : %v, attendu %d à %d", got, first, last)
	}
	for i, seq := range got {
		if seq != first+uint64(i) {
			t.Fatalf("messages relayés : %v, attendu %d à %d dans l'ordre", got, first, last)
		}
	}
}

func TestTheCollectorSaysHelloThenRelaysTheMessagesUnderItsOwnNumbers(t *testing.T) {
	session := newSession(0)
	r := start(t, cfg(), &fakeUplink{script: []any{session}}, &application.MemJournal{})
	if _, err := r.Receive(application.Relayed{Origin: application.EmitterAgent, Seq: 1, Payload: []byte("a")}); err != nil {
		t.Fatal(err)
	}
	give(t, r, 1, 2) // le plugin a sa propre séquence : ses messages 1 et 2 prennent les numéros 2 et 3 du collecteur

	eventually(t, "trois messages relayés", func() bool { return len(relayedSeqs(session.messages())) == 3 })
	hello := session.messages()[0].Hello
	if hello == nil || hello.RunID != "r1" || hello.Token != "jeton" || hello.ResumeAfterSeq != 0 {
		t.Fatalf("premier message : %+v", session.messages()[0])
	}
	inOrder(t, relayedSeqs(session.messages()), 1, 3)
	if first := session.messages()[1].Relayed; first.Origin != application.EmitterAgent || string(first.Payload) != "a" {
		t.Errorf("premier message relayé : %+v", first)
	}
}

// Spec nexus-collector, « Coupure brève » : les messages reçus pendant la coupure partent dans l'ordre à la reconnexion,
// et l'attente entre deux essais double.
func TestMessagesTakenDuringAnOutageLeaveInOrderAndTheWaitDoubles(t *testing.T) {
	session := newSession(0)
	var mu sync.Mutex
	var slept []time.Duration
	c := cfg()
	c.Sleep = func(d time.Duration) { mu.Lock(); slept = append(slept, d); mu.Unlock(); time.Sleep(time.Millisecond) }
	down := errors.New("hors ligne")
	r := start(t, c, &fakeUplink{script: []any{down, down, down, session}}, &application.MemJournal{})
	give(t, r, 1, 3)

	eventually(t, "messages relayés à la reconnexion", func() bool { return len(relayedSeqs(session.messages())) == 3 })
	inOrder(t, relayedSeqs(session.messages()), 1, 3)
	mu.Lock()
	defer mu.Unlock()
	if len(slept) < 3 || slept[1] != 2*slept[0] || slept[2] != 2*slept[1] {
		t.Fatalf("l'attente doit doubler à chaque échec : %v", slept)
	}
}

// Spec run-outbox, « File plus longue que la mémoire » : les messages d'une coupure plus longue que la fenêtre en mémoire
// arrivent tous, dans l'ordre, et aucune perte n'est déclarée.
func TestMessagesOfAnOutageLongerThanTheMemoryWindowAllArriveInOrder(t *testing.T) {
	later := newSession(0)
	later.autoAck = true
	c := cfg()
	c.OutboxSize = 2
	release := make(chan struct{})
	c.Sleep = func(time.Duration) { <-release }
	r := start(t, c, &fakeUplink{script: []any{errors.New("hors ligne"), later}}, &application.MemJournal{})
	give(t, r, 1, 5)
	close(release)

	eventually(t, "tous les messages relayés", func() bool { return len(relayedSeqs(later.messages())) == 5 })
	inOrder(t, relayedSeqs(later.messages()), 1, 5)
	if n := count(later.messages(), func(m application.Outbound) bool { return m.Lost != nil }); n != 0 {
		t.Errorf("%d pertes déclarées alors que le journal garde tout", n)
	}
}

// Spec nexus-collector, « Reprise après coupure » : seuls les messages non acquittés repartent après une reconnexion.
func TestAcknowledgedMessagesAreNotSentAgainAfterAReconnection(t *testing.T) {
	first, second := newSession(0), newSession(0)
	r := start(t, cfg(), &fakeUplink{script: []any{first, second}}, &application.MemJournal{})
	give(t, r, 1, 2)
	eventually(t, "deux messages relayés", func() bool { return len(relayedSeqs(first.messages())) == 2 })
	one := uint64(1)
	first.inbound <- application.Inbound{Ack: &one}
	eventually(t, "premier message acquitté", func() bool { return !r.Delivered() && len(first.inbound) == 0 })
	time.Sleep(20 * time.Millisecond)
	first.Close()

	eventually(t, "message renvoyé", func() bool { return len(relayedSeqs(second.messages())) == 1 })
	if h := second.messages()[0].Hello; h == nil || h.ResumeAfterSeq != 1 {
		t.Fatalf("Hello doit reprendre après le message 1 : %+v", second.messages()[0])
	}
	inOrder(t, relayedSeqs(second.messages()), 2, 2)
}

// Spec nexus-collector, « Certificat invalide » : rien n'est envoyé, les messages restent au journal, Run rend l'échec.
func TestAnUntrustedOperatorCertificateStopsTheCollectorAndKeepsTheJournal(t *testing.T) {
	journal := &application.MemJournal{}
	refused := &application.CertificateError{Cause: x509.UnknownAuthorityError{}}
	collector := application.New(cfg(), &fakeUplink{script: []any{refused}}, journal)
	if _, err := collector.Receive(message(1)); err != nil {
		t.Fatal(err)
	}

	err := collector.Run(context.Background())

	var definitive *application.ConnectionRefused
	if !errors.As(err, &definitive) || !errors.As(err, &refused) {
		t.Fatalf("Run = %v", err)
	}
	if kept, _ := journal.Read(0, 10); len(kept) != 1 {
		t.Fatalf("journal : %d messages, attendu celui qui n'est pas parti", len(kept))
	}
}

// Spec nexus-collector, « Battement de cœur » : le collecteur bat tant que nexus-agent signale que le run vit, et un
// battement n'entre pas au journal.
func TestTheCollectorBeatsOnlyWhileTheAgentSaysTheRunIsAlive(t *testing.T) {
	session, journal := newSession(0), &application.MemJournal{}
	r := start(t, cfg(), &fakeUplink{script: []any{session}}, journal)
	beats := func() int {
		return count(session.messages(), func(m application.Outbound) bool { return m.Heartbeat != nil })
	}
	time.Sleep(50 * time.Millisecond)
	if n := beats(); n != 0 {
		t.Fatalf("%d battements avant le premier signal de nexus-agent", n)
	}

	r.Alive()
	eventually(t, "battements envoyés", func() bool { return beats() >= 2 })
	if journal.Last() != 0 {
		t.Errorf("le journal a grossi de %d messages du fait des battements", journal.Last())
	}

	// nexus-agent se tait : passé trois intervalles, le collecteur ne bat plus.
	eventually(t, "battements arrêtés", func() bool { before := beats(); time.Sleep(50 * time.Millisecond); return beats() == before })
}

// Spec nexus-collector, « Annulation honorée » : l'annulation de l'opérateur est transmise à nexus-agent.
func TestACancellationOfTheOperatorIsHandedToThePodAgent(t *testing.T) {
	session, agent := newSession(0), &fakeBrake{}
	c := cfg()
	c.PodAgent = agent
	start(t, c, &fakeUplink{script: []any{session}}, &application.MemJournal{})
	eventually(t, "Hello envoyé", func() bool { return len(session.messages()) >= 1 })

	session.inbound <- application.Inbound{Cancel: true}
	eventually(t, "annulation transmise", func() bool { return agent.seen() == "cancel" })
}

// Le résultat du run est le dernier message : l'opérateur ferme le flux après l'avoir appliqué, le collecteur tient
// alors tout pour livré et ne se reconnecte pas.
func TestOnceTheOperatorClosesTheFlowAfterTheResultEverythingIsDelivered(t *testing.T) {
	session := newSession(0)
	uplink := &fakeUplink{script: []any{session}}
	r := start(t, cfg(), uplink, &application.MemJournal{})
	give(t, r, 1, 1)
	result := application.Relayed{Origin: application.EmitterAgent, Seq: 1, Result: true, Payload: []byte("r")}
	if _, err := r.Receive(result); err != nil {
		t.Fatal(err)
	}

	eventually(t, "livraison confirmée", r.Delivered)
	time.Sleep(30 * time.Millisecond)
	uplink.mu.Lock()
	attempts := uplink.attempts
	uplink.mu.Unlock()
	if attempts != 1 {
		t.Errorf("%d connexions, attendu une seule : le résultat est livré", attempts)
	}
	if err := r.end(t); err != nil {
		t.Errorf("Run = %v", err)
	}
}

// Spec run-outbox, « Renvoi demandé par l'opérateur » : le collecteur renvoie le message demandé et les suivants.
func TestAResendAskedByTheOperatorIsAnsweredFromTheJournal(t *testing.T) {
	session := newSession(0)
	r := start(t, cfg(), &fakeUplink{script: []any{session}}, &application.MemJournal{})
	give(t, r, 1, 3)
	eventually(t, "trois messages relayés", func() bool { return len(relayedSeqs(session.messages())) == 3 })

	after := uint64(1)
	session.inbound <- application.Inbound{Resend: &after}
	eventually(t, "messages renvoyés", func() bool { return len(relayedSeqs(session.messages())) == 5 })

	if seqs := relayedSeqs(session.messages()); seqs[3] != 2 || seqs[4] != 3 {
		t.Fatalf("messages relayés : %v, attendu 2 et 3 renvoyés dans l'ordre", seqs)
	}
	if n := count(session.messages(), func(m application.Outbound) bool { return m.Lost != nil }); n != 0 {
		t.Errorf("perte déclarée alors que le journal contient les messages demandés")
	}
}

// Un message que le journal ne contient plus est déclaré perdu à l'opérateur qui le redemande.
func TestAResendOfMessagesTheJournalNoLongerHoldsDeclaresThemLost(t *testing.T) {
	session := newSession(0)
	r := start(t, cfg(), &fakeUplink{script: []any{session}}, &application.MemJournal{})
	give(t, r, 1, 3)
	eventually(t, "trois messages relayés", func() bool { return len(relayedSeqs(session.messages())) == 3 })
	two := uint64(2)
	session.inbound <- application.Inbound{Ack: &two}
	eventually(t, "deux messages acquittés", func() bool { return len(session.inbound) == 0 })
	time.Sleep(20 * time.Millisecond)

	zero := uint64(0)
	session.inbound <- application.Inbound{Resend: &zero}
	var lost *application.LostRange
	eventually(t, "perte déclarée", func() bool {
		for _, m := range session.messages() {
			if m.Lost != nil {
				lost = m.Lost
			}
		}
		return lost != nil
	})
	if *lost != (application.LostRange{First: 1, Last: 2}) {
		t.Fatalf("perte déclarée : %+v, attendu les numéros 1 à 2", lost)
	}
	eventually(t, "message encore détenu renvoyé", func() bool { seqs := relayedSeqs(session.messages()); return len(seqs) == 4 && seqs[3] == 3 })
}

// Spec run-outbox, « Seuil de pause » et « Seuil de relance » : une coupure remplit le journal, awf est mis en pause ; la
// reconnexion le vide, awf est relancé.
func TestAnOutageThatFillsTheJournalPausesAwfAndTheDeliveryResumesIt(t *testing.T) {
	later, agent := newSession(0), &fakeBrake{}
	later.autoAck = true
	c := cfg()
	c.PodAgent, c.DiskLimit = agent, 10 // dix messages d'un octet dans le journal des tests
	release := make(chan struct{})
	c.Sleep = func(time.Duration) { <-release }
	r := start(t, c, &fakeUplink{script: []any{errors.New("hors ligne"), later}}, &application.MemJournal{})

	give(t, r, 1, 9)
	if agent.seen() != "pause" {
		t.Fatalf("à 90 %% : %q", agent.seen())
	}
	close(release)
	eventually(t, "relance demandée sous 30 %", func() bool { return agent.seen() == "pause,resume" })
}

// Spec run-outbox, « Limite atteinte » : le journal plein refuse le message, que son émetteur n'a donc pas pour acquitté.
func TestAFullJournalRefusesTheMessageAndItsNumberStaysFree(t *testing.T) {
	c := cfg()
	c.DiskLimit = 2
	release := make(chan struct{})
	c.Sleep = func(time.Duration) { <-release }
	defer close(release)
	r := start(t, c, &fakeUplink{script: []any{errors.New("hors ligne")}}, &application.MemJournal{})
	give(t, r, 1, 2)

	var full *application.JournalFull
	got, err := r.Receive(message(3))
	if !errors.As(err, &full) || got.Last != 2 {
		t.Fatalf("message 3 sur un journal plein : %+v, %v", got, err)
	}
}

// Spec run-outbox, « Coupure de plus de cinq minutes » : le retard se mesure sans qu'aucun message n'arrive, et l'alerte
// paraît dans le journal du sidecar pendant la coupure, une fois.
func TestALateDeliveryIsReportedInTheSidecarLogDuringTheOutage(t *testing.T) {
	var logs syncBuffer
	c := cfg()
	c.Logger = slog.New(slog.NewJSONHandler(&logs, nil))
	c.LateAfter, c.VeryLateAfter, c.WatchEvery = 40*time.Millisecond, time.Hour, 5*time.Millisecond
	release := make(chan struct{})
	c.Sleep = func(time.Duration) { <-release }
	defer close(release)
	r := start(t, c, &fakeUplink{script: []any{errors.New("hors ligne")}}, &application.MemJournal{})

	give(t, r, 1, 1)
	eventually(t, "alerte de retard", func() bool { return strings.Contains(logs.String(), `"alerte":"retard"`) })
	time.Sleep(30 * time.Millisecond)
	if n := strings.Count(logs.String(), `"alerte":"retard"`); n != 1 {
		t.Errorf("%d alertes de retard pour un seul franchissement", n)
	}
}

// Spec run-outbox, « Redémarrage du sidecar » et « Rejeu du plugin » : le collecteur redémarré relit son journal, et un
// message qu'il contient déjà reste un rejeu.
func TestARestartedCollectorStillTakesAMessageOfItsJournalForAReplay(t *testing.T) {
	journal := &application.MemJournal{}
	before := application.New(cfg(), &fakeUplink{}, journal)
	for seq := uint64(1); seq <= 2; seq++ {
		if got, err := before.Receive(message(seq)); err != nil || got.Verdict != application.Fresh {
			t.Fatalf("message %d : %+v, %v", seq, got, err)
		}
	}
	if _, err := before.Receive(application.Relayed{Origin: application.EmitterPlugin, Lost: &application.LostRange{First: 3, Last: 6}, Payload: []byte("l")}); err != nil {
		t.Fatal(err)
	}

	after := application.New(cfg(), &fakeUplink{}, journal)
	after.Greet(application.EmitterPlugin, 0) // l'accusé s'était perdu : le plugin se croit à zéro
	if got, err := after.Receive(message(2)); err != nil || got.Verdict != application.Replay || got.Last != 6 {
		t.Fatalf("message 2 après le redémarrage : %+v, %v ; attendu un rejeu, dernier numéro 6", got, err)
	}
	if journal.Last() != 3 {
		t.Fatalf("le journal a grossi d'un rejeu : %d messages", journal.Last())
	}
	if got, err := after.Receive(message(7)); err != nil || got.Verdict != application.Fresh {
		t.Fatalf("message 7 après le redémarrage : %+v, %v", got, err)
	}
	// Un émetteur dont le journal ne garde rien reprend au numéro de son Hello.
	after.Greet(application.EmitterAgent, 4)
	if got, _ := after.Receive(application.Relayed{Origin: application.EmitterAgent, Seq: 5, Payload: []byte("m")}); got.Verdict != application.Fresh {
		t.Fatalf("message 5 de l'agent après un Hello à 4 : %+v", got)
	}
}

type readableStates map[string][]byte

func (f readableStates) Read(path string) ([]byte, error) {
	content, ok := f[path]
	if !ok {
		return nil, errors.New("absent")
	}
	return content, nil
}

func stateRef(content string) application.Relayed {
	sum := sha256.Sum256([]byte(content))
	return application.Relayed{Origin: application.EmitterAgent, Seq: 1, Payload: []byte("ref"),
		State: &application.StateRef{ExecutionID: "exec-1", Path: "/states/run.json", Size: uint64(len(content)), Sum: sum[:]}}
}

// sendsState remet la référence au collecteur et rend ce qui part vers l'opérateur à sa place.
func sendsState(t *testing.T, files application.StateReader, ref application.Relayed) (*application.StateUpload, *application.MemJournal, string) {
	t.Helper()
	session, journal := newSession(0), &application.MemJournal{}
	var logs syncBuffer
	c := cfg()
	c.StateFiles, c.Logger = files, slog.New(slog.NewJSONHandler(&logs, nil))
	r := start(t, c, &fakeUplink{script: []any{session}}, journal)
	if got, err := r.Receive(ref); err != nil || got.Verdict != application.Fresh {
		t.Fatalf("référence : %+v, %v", got, err)
	}
	var up *application.StateUpload
	eventually(t, "fichier d'état envoyé", func() bool {
		for _, m := range session.messages() {
			if m.State != nil {
				up = m.State
			}
			if m.Relayed != nil {
				t.Errorf("la référence est partie telle quelle vers l'opérateur")
			}
		}
		return up != nil
	})
	return up, journal, logs.String()
}

// Spec run-outbox, « Run suspendu » : le journal ne garde que la référence, l'opérateur reçoit le contenu du fichier.
func TestAStateFileIsReadWhenItIsSentAndTheJournalKeepsOnlyItsReference(t *testing.T) {
	content := strings.Repeat("state ", 200)
	up, journal, _ := sendsState(t, readableStates{"/states/run.json": []byte(content)}, stateRef(content))

	if !up.Valid || string(up.Content) != content || up.Seq != 1 || up.ExecutionID != "exec-1" || up.Origin != application.EmitterAgent {
		t.Fatalf("fichier envoyé : valide %v, %d octets, numéro %d, exécution %q, origine %q", up.Valid, len(up.Content), up.Seq, up.ExecutionID, up.Origin)
	}
	// Le faux opérateur n'acquitte pas : la référence est encore au journal, sans le contenu.
	kept, err := journal.Read(0, 10)
	if err != nil || len(kept) != 1 || kept[0].Message.State != nil || string(kept[0].Message.Relayed.Payload) != "ref" {
		t.Fatalf("journal : %+v, %v ; attendu la seule référence", kept, err)
	}
}

// Spec run-outbox, « Fichier modifié avant l'envoi » : le fichier n'est pas envoyé, l'écart part à sa place.
func TestAStateFileThatChangedSinceItsReferenceIsNotSent(t *testing.T) {
	for name, files := range map[string]readableStates{
		"modifié": {"/states/run.json": []byte("autre contenu")},
		"absent":  {},
	} {
		up, _, logs := sendsState(t, files, stateRef("contenu attendu"))
		if up.Valid || up.Content != nil || up.Seq != 1 || up.Size != uint64(len("contenu attendu")) {
			t.Errorf("%s : valide %v, %d octets, numéro %d, taille %d", name, up.Valid, len(up.Content), up.Seq, up.Size)
		}
		if !strings.Contains(logs, "il n'est pas envoyé") {
			t.Errorf("%s : l'écart n'est pas journalisé : %s", name, logs)
		}
	}
}

func TestWithoutAReaderAStateFileIsNotSent(t *testing.T) {
	if up, _, _ := sendsState(t, nil, stateRef("contenu")); up.Valid {
		t.Fatalf("fichier envoyé sans lecteur : %+v", up)
	}
}

// journalOf rend un journal qui garde n messages du plugin, dont le résultat du run en dernier, les acked premiers acquittés.
func journalOf(t *testing.T, n, acked uint64) *application.MemJournal {
	t.Helper()
	journal := &application.MemJournal{}
	before := application.New(cfg(), &fakeUplink{}, journal)
	for seq := uint64(1); seq <= n; seq++ {
		m := message(seq)
		m.Result = seq == n
		if _, err := before.Receive(m); err != nil {
			t.Fatal(err)
		}
	}
	if err := journal.Ack(acked); err != nil {
		t.Fatal(err)
	}
	return journal
}

// Spec run-outbox, « Résultat resté dans le journal » : le rattrapage envoie ce qui suit le dernier numéro acquitté,
// résultat compris, sans battement, puis rend la main.
func TestADrainSendsWhatFollowsTheLastAcknowledgedNumberThenEnds(t *testing.T) {
	session := newSession(0)
	collector := application.New(cfg(), &fakeUplink{script: []any{session}}, journalOf(t, 4, 1))

	if err := collector.Drain(context.Background()); err != nil {
		t.Fatalf("Drain = %v", err)
	}
	if h := session.messages()[0].Hello; h == nil || h.ResumeAfterSeq != 1 {
		t.Fatalf("Hello : %+v", session.messages()[0])
	}
	inOrder(t, relayedSeqs(session.messages()), 2, 4)
	if n := count(session.messages(), func(m application.Outbound) bool { return m.Heartbeat != nil }); n != 0 {
		t.Errorf("%d battements pendant un rattrapage", n)
	}
	if !collector.Delivered() {
		t.Error("le journal n'est pas tenu pour livré")
	}
}

// Sans résultat dans le journal, le rattrapage s'arrête quand l'opérateur a acquitté le dernier message.
func TestADrainWithoutAResultEndsAtTheLastAcknowledgement(t *testing.T) {
	session, journal := newSession(0), &application.MemJournal{}
	session.autoAck = true
	before := application.New(cfg(), &fakeUplink{}, journal)
	for seq := uint64(1); seq <= 3; seq++ {
		if _, err := before.Receive(message(seq)); err != nil {
			t.Fatal(err)
		}
	}
	collector := application.New(cfg(), &fakeUplink{script: []any{session}}, journal)
	if err := collector.Drain(context.Background()); err != nil {
		t.Fatalf("Drain = %v", err)
	}
	inOrder(t, relayedSeqs(session.messages()), 1, 3)
}

// Spec run-outbox, « Journal déjà entièrement acquitté » : le rattrapage sort en succès sans rien envoyer.
func TestADrainOfADeliveredJournalConnectsToNobody(t *testing.T) {
	uplink := &fakeUplink{script: []any{newSession(0)}}
	collector := application.New(cfg(), uplink, journalOf(t, 3, 3))
	if err := collector.Drain(context.Background()); err != nil {
		t.Fatalf("Drain = %v", err)
	}
	if uplink.attempts != 0 {
		t.Errorf("%d connexions pour un journal déjà livré", uplink.attempts)
	}
}

// Spec run-outbox, « Opérateur injoignable pendant le rattrapage » : l'attente entre deux essais croît, et le rattrapage
// échoue à la fin de sa durée sans avoir touché au journal.
func TestADrainThatCannotReachTheOperatorFailsAtItsDeadlineAndKeepsTheJournal(t *testing.T) {
	journal := journalOf(t, 3, 1)
	var mu sync.Mutex
	var slept []time.Duration
	c := cfg()
	c.Sleep = func(d time.Duration) { mu.Lock(); slept = append(slept, d); mu.Unlock(); time.Sleep(d) }
	collector := application.New(c, &fakeUplink{script: []any{errors.New("hors ligne")}}, journal)
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Millisecond)
	defer cancel()

	err := collector.Drain(ctx)

	var late *application.DrainTimedOut
	if !errors.As(err, &late) || late.Pending != 2 || !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("Drain = %v", err)
	}
	if kept, _ := journal.Read(0, 10); len(kept) != 2 || journal.Acked() != 1 {
		t.Fatalf("journal après l'échec : %d messages, acquitté jusqu'à %d", len(kept), journal.Acked())
	}
	mu.Lock()
	defer mu.Unlock()
	if len(slept) < 2 || slept[1] != 2*slept[0] {
		t.Fatalf("l'attente doit croître : %v", slept)
	}
}

// Le fichier d'état d'un run à reprendre se demande à l'opérateur sur la liaison ; sa réponse revient à qui l'a demandé.
func TestTheStateFileOfARunToResumeIsAskedToTheOperator(t *testing.T) {
	session := newSession(0)
	r := start(t, cfg(), &fakeUplink{script: []any{session}}, &application.MemJournal{})
	type fetched struct {
		content []byte
		err     error
	}
	ask := func() chan fetched {
		got := make(chan fetched, 1)
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			content, err := r.Fetch(ctx)
			got <- fetched{content, err}
		}()
		return got
	}
	queries := func() int {
		return count(session.messages(), func(m application.Outbound) bool { return m.StateQuery })
	}

	first := ask()
	eventually(t, "demande envoyée", func() bool { return queries() == 1 })
	session.inbound <- application.Inbound{State: &application.RestoredState{Content: []byte("state"), Valid: true}}
	if got := <-first; got.err != nil || string(got.content) != "state" {
		t.Fatalf("Fetch = %q, %v", got.content, got.err)
	}

	second := ask()
	eventually(t, "seconde demande envoyée", func() bool { return queries() == 2 })
	session.inbound <- application.Inbound{State: &application.RestoredState{Content: []byte("x")}} // empreinte fausse
	var missing *application.StateMissing
	if got := <-second; !errors.As(got.err, &missing) {
		t.Fatalf("Fetch d'un fichier invalide = %q, %v", got.content, got.err)
	}

	// Le flux tombe avant la réponse : la demande échoue au lieu d'attendre sans fin.
	third := ask()
	eventually(t, "troisième demande envoyée", func() bool { return queries() == 3 })
	session.Close()
	var lost *application.FlowLost
	if got := <-third; !errors.As(got.err, &lost) {
		t.Fatalf("Fetch sur un flux tombé = %v", got.err)
	}
}

func TestAFetchWithoutALinkEndsWithItsContext(t *testing.T) {
	c := cfg()
	release := make(chan struct{})
	c.Sleep = func(time.Duration) { <-release }
	defer close(release)
	r := start(t, c, &fakeUplink{script: []any{errors.New("hors ligne")}}, &application.MemJournal{})
	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Millisecond)
	defer cancel()
	if _, err := r.Fetch(ctx); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("Fetch sans liaison = %v", err)
	}
}
