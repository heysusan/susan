package podsocket_test

import (
	"context"
	"crypto/sha256"
	"errors"
	"io"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"

	"github.com/gplanchat/susan/internal/agentproto/contracttest"
	agentv1 "github.com/gplanchat/susan/internal/agentproto/nexus/agent/v1"
	"github.com/gplanchat/susan/internal/collector/application"
	"github.com/gplanchat/susan/internal/collector/infrastructure/journal"
	"github.com/gplanchat/susan/internal/collector/infrastructure/podsocket"
	"github.com/gplanchat/susan/internal/collector/infrastructure/statefs"
)

// Le contrat du protocole, contre le vrai serveur sur une vraie socket Unix, la vraie application du collecteur et son
// vrai journal sur disque. Seul l'opérateur manque : la liaison montante reste coupée.

type offline struct{}

func (offline) Connect(ctx context.Context) (application.Session, error) {
	<-ctx.Done()
	return nil, ctx.Err()
}

// recording note ce que le collecteur écrit au journal pour le compte d'un émetteur du pod.
type recording struct {
	application.Journal
	mu       sync.Mutex
	messages []*agentv1.AgentMessage
	origins  []application.Emitter
	seqs     []uint64
	lost     []contracttest.LostRange
	refuse   error
}

var wire = map[application.Emitter]agentv1.Emitter{
	application.EmitterAgent: agentv1.Emitter_EMITTER_AGENT, application.EmitterPlugin: agentv1.Emitter_EMITTER_PLUGIN,
}

func (r *recording) Append(m application.Outbound) (application.Entry, error) {
	r.mu.Lock()
	refuse := r.refuse
	r.mu.Unlock()
	if refuse != nil {
		return application.Entry{}, refuse
	}
	entry, err := r.Journal.Append(m)
	if err == nil && m.Relayed != nil {
		msg := &agentv1.AgentMessage{}
		if err := proto.Unmarshal(m.Relayed.Payload, msg); err != nil {
			return entry, err
		}
		r.mu.Lock()
		defer r.mu.Unlock()
		r.messages = append(r.messages, msg)
		if l := m.Relayed.Lost; l != nil {
			r.lost = append(r.lost, contracttest.LostRange{Emitter: wire[m.Relayed.Origin], First: l.First, Last: l.Last})
		} else {
			r.origins, r.seqs = append(r.origins, m.Relayed.Origin), append(r.seqs, m.Relayed.Seq)
		}
	}
	return entry, err
}

func (r *recording) written() []*agentv1.AgentMessage {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]*agentv1.AgentMessage(nil), r.messages...)
}

type seeded struct {
	mu      sync.Mutex
	content []byte
}

func (s *seeded) Fetch(context.Context) ([]byte, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.content == nil {
		return nil, &application.StateMissing{}
	}
	return s.content, nil
}

type collector struct {
	contracttest.Server
	server  *podsocket.Server
	journal *recording
	socket  string
	dir     string
}

func collectorUnderTest(t *testing.T) collector { return collectorBuilt(t, offline{}, false) }

func collectorWith(t *testing.T, uplink application.Uplink) collector {
	return collectorBuilt(t, uplink, false)
}

// collectorBuilt assemble le collecteur. Avec fromOperator, le fichier d'état d'une reprise vient de la liaison, comme
// dans le binaire ; sinon du faux que le contrat amorce.
func collectorBuilt(t *testing.T, uplink application.Uplink, fromOperator bool) collector {
	t.Helper()
	dir := t.TempDir()
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	disk, err := journal.Open(filepath.Join(dir, "journal"))
	if err != nil {
		t.Fatal(err)
	}
	rec := &recording{Journal: journal.Store{Journal: disk}}
	states := &seeded{}
	server := podsocket.NewServer("run-1", filepath.Join(dir, "state"), log)
	app := application.New(application.Config{RunID: "run-1", Logger: log, PodAgent: server, HeartbeatEvery: 10 * time.Millisecond, StateFiles: statefs.Reader{Roots: []string{dir}}}, uplink, rec)
	if fromOperator {
		server.Bind(app, app)
	} else {
		server.Bind(app, states)
	}

	ctx, stop := context.WithCancel(context.Background())
	ran := make(chan struct{})
	go func() { defer close(ran); _ = app.Run(ctx) }()
	socket := filepath.Join(dir, "collector.sock")
	listener, err := podsocket.Listen(socket)
	if err != nil {
		t.Fatal(err)
	}
	go func() { _ = server.Serve(ctx, listener) }()
	conn, err := grpc.NewClient("unix://"+socket, grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		conn.Close()
		stop()
		<-ran
		_ = disk.Close()
	})

	return collector{server: server, journal: rec, socket: socket, dir: dir, Server: contracttest.Server{
		Client: agentv1.NewControlPlaneClient(conn), RunID: "run-1", Token: "",
		Cancel: server.Cancel,
		SeedStateFile: func(content []byte) {
			states.mu.Lock()
			defer states.mu.Unlock()
			states.content = content
		},
		StoredStateFile: func() []byte {
			for _, msg := range rec.written() {
				if ref := msg.GetStateFile(); ref != nil {
					content, err := os.ReadFile(ref.GetPath())
					if err != nil {
						t.Errorf("le fichier d'état référencé au journal est illisible : %v", err)
					}
					return content
				}
			}
			return nil
		},
		Applied: func() []contracttest.Applied {
			rec.mu.Lock()
			defer rec.mu.Unlock()
			var out []contracttest.Applied
			for i, origin := range rec.origins {
				out = append(out, contracttest.Applied{Emitter: wire[origin], Seq: rec.seqs[i]})
			}
			return out
		},
		Lost: func() []contracttest.LostRange {
			rec.mu.Lock()
			defer rec.mu.Unlock()
			return append([]contracttest.LostRange(nil), rec.lost...)
		},
	}}
}

func TestTheCollectorHonoursTheContractOfTheRunProtocol(t *testing.T) {
	for _, c := range contracttest.Cases() {
		t.Run(c.Name, func(t *testing.T) { c.Run(t, collectorUnderTest(t).Server) })
	}
}

// flow ouvre le flux d'un émetteur et rend de quoi envoyer et lire.
func flow(t *testing.T, c collector, run string, emitter agentv1.Emitter) agentv1.ControlPlane_ConnectClient {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	t.Cleanup(cancel)
	stream, err := c.Client.Connect(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := stream.Send(&agentv1.AgentMessage{Body: &agentv1.AgentMessage_Hello{Hello: &agentv1.Hello{RunId: run, Emitter: emitter}}}); err != nil {
		t.Fatal(err)
	}
	return stream
}

func event(seq uint64) *agentv1.AgentMessage {
	return &agentv1.AgentMessage{Body: &agentv1.AgentMessage_Event{Event: &agentv1.Event{Seq: seq, Step: "build"}}}
}

func TestTheSocketIsAUnixSocketAndNoNetworkAddressAnswers(t *testing.T) {
	c := collectorUnderTest(t)
	info, err := os.Stat(c.socket)
	if err != nil || info.Mode()&os.ModeSocket == 0 {
		t.Fatalf("%s n'est pas une socket Unix : %v", c.socket, err)
	}
	// Serve ne prend qu'un *net.UnixListener : le collecteur n'a aucun moyen d'ouvrir un port.
	var serve func(context.Context, *net.UnixListener) error = c.server.Serve
	_ = serve
}

func TestAMessageOfThePluginIsWrittenWithItsOrigin(t *testing.T) {
	c := collectorUnderTest(t)
	stream := flow(t, c, "run-1", agentv1.Emitter_EMITTER_PLUGIN)
	if err := stream.Send(event(1)); err != nil {
		t.Fatal(err)
	}
	if ack, err := stream.Recv(); err != nil || ack.GetAck().GetSeq() != 1 {
		t.Fatalf("accusé : %v, %v", ack, err)
	}
	written := c.journal.written()
	if len(written) != 1 || written[0].GetOrigin() != agentv1.Emitter_EMITTER_PLUGIN || written[0].GetEvent().GetStep() != "build" {
		t.Fatalf("journal : %v", written)
	}
}

// Scénario « Rejeu du plugin » : un message déjà écrit est acquitté et le journal ne grossit pas.
func TestAReplayIsAcknowledgedAndTheJournalDoesNotGrow(t *testing.T) {
	c := collectorUnderTest(t)
	stream := flow(t, c, "run-1", agentv1.Emitter_EMITTER_PLUGIN)
	for _, seq := range []uint64{1, 1} {
		if err := stream.Send(event(seq)); err != nil {
			t.Fatal(err)
		}
		if ack, err := stream.Recv(); err != nil || ack.GetAck().GetSeq() != 1 {
			t.Fatalf("accusé : %v, %v", ack, err)
		}
	}
	if n := len(c.journal.written()); n != 1 {
		t.Fatalf("%d messages au journal après un rejeu, attendu 1", n)
	}
}

func TestAFlowForAnotherRunIsRefused(t *testing.T) {
	c := collectorUnderTest(t)
	stream := flow(t, c, "run-2", agentv1.Emitter_EMITTER_PLUGIN)
	if _, err := stream.Recv(); status.Code(err) != codes.PermissionDenied {
		t.Fatalf("flux d'un autre run : %v", err)
	}
}

// Scénario « Écriture impossible » : l'émetteur reçoit un refus avec une cause lisible, et le message n'est pas acquitté.
func TestAMessageTheJournalCannotWriteIsRefusedWithAReadableCause(t *testing.T) {
	for want, cause := range map[codes.Code]error{
		codes.Unavailable:       errors.New("disque en lecture seule"),
		codes.ResourceExhausted: &application.JournalFull{},
	} {
		c := collectorUnderTest(t)
		c.journal.mu.Lock()
		c.journal.refuse = cause
		c.journal.mu.Unlock()
		stream := flow(t, c, "run-1", agentv1.Emitter_EMITTER_PLUGIN)
		if err := stream.Send(event(1)); err != nil {
			t.Fatal(err)
		}
		_, err := stream.Recv()
		if status.Code(err) != want || status.Convert(err).Message() == "" {
			t.Fatalf("refus attendu %v : %v", want, err)
		}
	}
}

func TestPauseAndResumeReachTheAgentAndNotThePlugin(t *testing.T) {
	c := collectorUnderTest(t)
	agent := flow(t, c, "run-1", agentv1.Emitter_EMITTER_AGENT)
	plugin := flow(t, c, "run-1", agentv1.Emitter_EMITTER_PLUGIN)
	for _, s := range []agentv1.ControlPlane_ConnectClient{agent, plugin} { // les deux flux sont ouverts côté serveur
		if err := s.Send(event(1)); err != nil {
			t.Fatal(err)
		}
		if _, err := s.Recv(); err != nil {
			t.Fatal(err)
		}
	}
	c.server.Pause()
	c.server.Resume()
	if m, err := agent.Recv(); err != nil || m.GetPause() == nil {
		t.Fatalf("pause : %v, %v", m, err)
	}
	if m, err := agent.Recv(); err != nil || m.GetResume() == nil {
		t.Fatalf("relance : %v, %v", m, err)
	}
	if err := plugin.Send(event(2)); err != nil {
		t.Fatal(err)
	}
	if m, err := plugin.Recv(); err != nil || m.GetAck().GetSeq() != 2 {
		t.Fatalf("le plugin ne reçoit que ses accusés : %v, %v", m, err)
	}
}

func TestTheDeliveryIsCompleteOnlyOnceTheOperatorHoldsEverything(t *testing.T) {
	c := collectorUnderTest(t)
	stream := flow(t, c, "run-1", agentv1.Emitter_EMITTER_AGENT)
	query := &agentv1.AgentMessage{Body: &agentv1.AgentMessage_DeliveryQuery{DeliveryQuery: &agentv1.DeliveryQuery{}}}
	if err := stream.Send(query); err != nil {
		t.Fatal(err)
	}
	if m, err := stream.Recv(); err != nil || !m.GetDelivered().GetComplete() {
		t.Fatalf("journal vide : %v, %v", m, err)
	}
	if err := stream.Send(event(1)); err != nil {
		t.Fatal(err)
	}
	if _, err := stream.Recv(); err != nil {
		t.Fatal(err)
	}
	if err := stream.Send(query); err != nil {
		t.Fatal(err)
	}
	if m, err := stream.Recv(); err != nil || m.GetDelivered() == nil || m.GetDelivered().GetComplete() {
		t.Fatalf("un message attend l'opérateur : %v, %v", m, err)
	}
}

func TestListenReplacesTheSocketOfAPreviousSidecar(t *testing.T) {
	path := filepath.Join(t.TempDir(), "collector.sock")
	first, err := podsocket.Listen(path)
	if err != nil {
		t.Fatal(err)
	}
	first.SetUnlinkOnClose(false) // un sidecar tué laisse sa socket
	first.Close()
	second, err := podsocket.Listen(path)
	if err != nil {
		t.Fatalf("la socket laissée n'est pas remplacée : %v", err)
	}
	second.Close()
	var failed *podsocket.ListenFailed
	if _, err := podsocket.Listen(filepath.Join(path, "absent", "collector.sock")); !errors.As(err, &failed) {
		t.Fatalf("dossier absent : %v", err)
	}
}

// gated est la liaison vers l'opérateur : coupée jusqu'à ce que le test l'ouvre, puis une session qui note ce qui part.
type gated struct {
	open    chan struct{}
	session *link
}

func newGated() *gated {
	return &gated{open: make(chan struct{}), session: &link{in: make(chan application.Inbound, 16), closed: make(chan struct{})}}
}

func (g *gated) Connect(ctx context.Context) (application.Session, error) {
	select {
	case <-g.open:
		return g.session, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

type link struct {
	mu     sync.Mutex
	sent   []application.Outbound
	in     chan application.Inbound
	closed chan struct{}
	once   sync.Once
}

func (l *link) Send(m application.Outbound) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.sent = append(l.sent, m)
	return nil
}

func (l *link) Receive() (application.Inbound, error) {
	select {
	case in := <-l.in:
		return in, nil
	case <-l.closed:
		return application.Inbound{}, io.EOF
	}
}

func (l *link) Close() error { l.once.Do(func() { close(l.closed) }); return nil }

// relayed rend les messages relayés partis vers l'opérateur, décodés, avec le numéro que le collecteur leur a donné.
func (l *link) relayed(t *testing.T) (msgs []*agentv1.AgentMessage, seqs []uint64) {
	t.Helper()
	l.mu.Lock()
	defer l.mu.Unlock()
	for _, m := range l.sent {
		if m.Relayed == nil {
			continue
		}
		msg := &agentv1.AgentMessage{}
		if err := proto.Unmarshal(m.Relayed.Payload, msg); err != nil {
			t.Fatal(err)
		}
		msgs, seqs = append(msgs, msg), append(seqs, m.Relayed.Seq)
	}
	return msgs, seqs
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

func exchange(t *testing.T, stream agentv1.ControlPlane_ConnectClient, msg *agentv1.AgentMessage) *agentv1.ControlMessage {
	t.Helper()
	if err := stream.Send(msg); err != nil {
		t.Fatal(err)
	}
	answer, err := stream.Recv()
	if err != nil {
		t.Fatal(err)
	}
	return answer
}

// Scénario « Demande pendant une coupure réseau » : la demande est écrite au journal, nexus.ask reçoit son accusé, et la
// demande part à l'opérateur à la reconnexion, sous le numéro du collecteur et avec le plugin pour origine.
func TestARequestAskedDuringAnOutageIsAcknowledgedThenSentAtTheReconnection(t *testing.T) {
	uplink := newGated()
	c := collectorWith(t, uplink)
	plugin := flow(t, c, "run-1", agentv1.Emitter_EMITTER_PLUGIN)
	request := &agentv1.AgentMessage{Body: &agentv1.AgentMessage_Request{Request: &agentv1.Request{Seq: 1, QuestionId: "q1", Kind: "decision"}}}

	if ack := exchange(t, plugin, request); ack.GetAck().GetSeq() != 1 {
		t.Fatalf("accusé pendant la coupure : %v", ack)
	}
	if msgs, _ := uplink.session.relayed(t); len(msgs) != 0 {
		t.Fatalf("la demande est partie alors que la liaison est coupée : %v", msgs)
	}
	close(uplink.open)
	eventually(t, "demande envoyée à la reconnexion", func() bool { msgs, _ := uplink.session.relayed(t); return len(msgs) == 1 })
	msgs, seqs := uplink.session.relayed(t)
	if msgs[0].GetRequest().GetQuestionId() != "q1" || msgs[0].GetOrigin() != agentv1.Emitter_EMITTER_PLUGIN || seqs[0] != 1 {
		t.Fatalf("demande relayée : %v, numéro %d", msgs[0], seqs[0])
	}
}

// Scénario « Annulation honorée » : nexus-agent reçoit l'annulation de l'opérateur, et l'opérateur reçoit le résultat annulé.
func TestACancellationReachesTheAgentAndItsResultGoesBackToTheOperator(t *testing.T) {
	uplink := newGated()
	close(uplink.open)
	c := collectorWith(t, uplink)
	agent := flow(t, c, "run-1", agentv1.Emitter_EMITTER_AGENT)
	exchange(t, agent, event(1))

	uplink.session.in <- application.Inbound{Cancel: true}
	if m, err := agent.Recv(); err != nil || m.GetCancel() == nil {
		t.Fatalf("annulation : %v, %v", m, err)
	}
	result := &agentv1.AgentMessage{Body: &agentv1.AgentMessage_Result{Result: &agentv1.Result{Seq: 2, ExitCode: 143, Cancelled: true}}}
	if ack := exchange(t, agent, result); ack.GetAck().GetSeq() != 2 {
		t.Fatalf("accusé du résultat : %v", ack)
	}
	eventually(t, "résultat annulé relayé", func() bool {
		msgs, _ := uplink.session.relayed(t)
		return len(msgs) == 2 && msgs[1].GetResult().GetCancelled()
	})
}

// Scénario « Perte déclarée par un émetteur du pod » : la déclaration prend sa place dans la séquence du collecteur et
// garde la plage et l'origine du plugin.
func TestALossDeclaredByThePluginTakesItsPlaceInTheSequenceOfTheCollector(t *testing.T) {
	uplink := newGated()
	close(uplink.open)
	c := collectorWith(t, uplink)
	plugin := flow(t, c, "run-1", agentv1.Emitter_EMITTER_PLUGIN)
	exchange(t, plugin, event(1))
	lost := &agentv1.AgentMessage{Body: &agentv1.AgentMessage_Lost{Lost: &agentv1.Lost{FirstSeq: 2, LastSeq: 3}}}
	if ack := exchange(t, plugin, lost); ack.GetAck().GetSeq() != 3 {
		t.Fatalf("accusé de la perte : %v", ack)
	}
	exchange(t, plugin, event(4))

	eventually(t, "trois messages relayés", func() bool { msgs, _ := uplink.session.relayed(t); return len(msgs) == 3 })
	msgs, seqs := uplink.session.relayed(t)
	if seqs[0] != 1 || seqs[1] != 2 || seqs[2] != 3 {
		t.Fatalf("numéros du collecteur : %v, attendu 1, 2, 3", seqs)
	}
	if l := msgs[1].GetLost(); l.GetFirstSeq() != 2 || l.GetLastSeq() != 3 || msgs[1].GetOrigin() != agentv1.Emitter_EMITTER_PLUGIN {
		t.Fatalf("perte relayée : %v", msgs[1])
	}
}

// La livraison incomplète est dite tout de suite ; la confirmation suit dès que l'opérateur a tout acquitté.
func TestTheDeliveryIsConfirmedOnceTheOperatorAcknowledgesEverything(t *testing.T) {
	uplink := newGated()
	close(uplink.open)
	c := collectorWith(t, uplink)
	agent := flow(t, c, "run-1", agentv1.Emitter_EMITTER_AGENT)
	exchange(t, agent, event(1))
	query := &agentv1.AgentMessage{Body: &agentv1.AgentMessage_DeliveryQuery{DeliveryQuery: &agentv1.DeliveryQuery{}}}
	if m := exchange(t, agent, query); m.GetDelivered() == nil || m.GetDelivered().GetComplete() {
		t.Fatalf("un message attend l'opérateur : %v", m)
	}

	eventually(t, "message relayé", func() bool { msgs, _ := uplink.session.relayed(t); return len(msgs) == 1 })
	seq := uint64(1)
	uplink.session.in <- application.Inbound{Ack: &seq}
	if m, err := agent.Recv(); err != nil || !m.GetDelivered().GetComplete() {
		t.Fatalf("confirmation de livraison : %v, %v", m, err)
	}
}

func (l *link) state() *application.StateUpload {
	l.mu.Lock()
	defer l.mu.Unlock()
	for _, m := range l.sent {
		if m.State != nil {
			return m.State
		}
	}
	return nil
}

// Scénarios « Run suspendu » et « Fichier modifié avant l'envoi », de la socket à la liaison : nexus-agent signale le
// fichier par son chemin, le collecteur le lit quand il l'envoie.
func TestAStateFileSignalledByItsPathIsReadWhenTheLinkOpens(t *testing.T) {
	for name, changed := range map[string]bool{"intact": false, "modifié pendant la coupure": true} {
		t.Run(name, func(t *testing.T) {
			uplink := newGated()
			c := collectorWith(t, uplink)
			path, content := filepath.Join(c.dir, "run.json"), []byte("state of the run")
			if err := os.WriteFile(path, content, 0o600); err != nil {
				t.Fatal(err)
			}
			sum := sha256.Sum256(content)
			agent := flow(t, c, "run-1", agentv1.Emitter_EMITTER_AGENT)
			ref := &agentv1.AgentMessage{Body: &agentv1.AgentMessage_StateFile{StateFile: &agentv1.StateFile{
				Seq: 1, ExecutionId: "exec-1", Path: path, Size: uint64(len(content)), Sha256: sum[:],
			}}}
			if ack := exchange(t, agent, ref); ack.GetAck().GetSeq() != 1 {
				t.Fatalf("accusé de la référence : %v", ack)
			}
			if written := c.journal.written(); len(written) != 1 || len(written[0].GetStateFile().GetChunk()) != 0 || written[0].GetStateFile().GetPath() != path {
				t.Fatalf("journal : %v, attendu la seule référence", written)
			}
			if changed {
				if err := os.WriteFile(path, []byte("another state"), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			close(uplink.open)
			eventually(t, "fichier d'état parti vers l'opérateur", func() bool { return uplink.session.state() != nil })
			up := uplink.session.state()
			if up.Valid == changed || (up.Valid && string(up.Content) != string(content)) || up.Seq != 1 {
				t.Fatalf("fichier parti : valide %v, %q, numéro %d", up.Valid, up.Content, up.Seq)
			}
		})
	}
}

func (l *link) beats() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	n := 0
	for _, m := range l.sent {
		if m.Heartbeat != nil {
			n++
		}
	}
	return n
}

// Spec nexus-collector, « Battement de cœur » : le collecteur bat vers l'opérateur quand nexus-agent dit le run vivant ;
// le battement du plugin ne compte pas, et aucun n'entre au journal.
func TestTheHeartbeatOfTheAgentKeepsTheCollectorBeating(t *testing.T) {
	uplink := newGated()
	close(uplink.open)
	c := collectorWith(t, uplink)
	beat := &agentv1.AgentMessage{Body: &agentv1.AgentMessage_Heartbeat{Heartbeat: &agentv1.Heartbeat{}}}

	plugin := flow(t, c, "run-1", agentv1.Emitter_EMITTER_PLUGIN)
	if err := plugin.Send(beat); err != nil {
		t.Fatal(err)
	}
	exchange(t, plugin, event(1)) // le battement du plugin est traité
	time.Sleep(50 * time.Millisecond)
	if n := uplink.session.beats(); n != 0 {
		t.Fatalf("%d battements alors que seul le plugin a parlé", n)
	}

	agent := flow(t, c, "run-1", agentv1.Emitter_EMITTER_AGENT)
	if err := agent.Send(beat); err != nil {
		t.Fatal(err)
	}
	eventually(t, "battement du collecteur", func() bool { return uplink.session.beats() >= 1 })
	if n := len(c.journal.written()); n != 1 {
		t.Errorf("%d messages au journal, attendu le seul événement du plugin", n)
	}
}

// Le résultat du run est marqué : c'est après lui que l'opérateur ferme le flux.
func TestTheResultOfTheRunIsMarkedWhenItIsRelayed(t *testing.T) {
	uplink := newGated()
	close(uplink.open)
	c := collectorWith(t, uplink)
	agent := flow(t, c, "run-1", agentv1.Emitter_EMITTER_AGENT)
	exchange(t, agent, event(1))
	exchange(t, agent, &agentv1.AgentMessage{Body: &agentv1.AgentMessage_Result{Result: &agentv1.Result{Seq: 2}}})

	eventually(t, "deux messages relayés", func() bool { msgs, _ := uplink.session.relayed(t); return len(msgs) == 2 })
	uplink.session.mu.Lock()
	defer uplink.session.mu.Unlock()
	var marks []bool
	for _, m := range uplink.session.sent {
		if m.Relayed != nil {
			marks = append(marks, m.Relayed.Result)
		}
	}
	if len(marks) != 2 || marks[0] || !marks[1] {
		t.Fatalf("marques de résultat : %v, attendu le seul second message", marks)
	}
}

// Spec run-agent, « Reprise dans un pod vierge », vue du collecteur : la demande de nexus-agent part à l'opérateur, dont
// la réponse lui revient par morceaux.
func TestTheStateFileAskedByTheAgentComesFromTheOperator(t *testing.T) {
	uplink := newGated()
	close(uplink.open)
	c := collectorBuilt(t, uplink, true)
	agent := flow(t, c, "run-1", agentv1.Emitter_EMITTER_AGENT)
	if err := agent.Send(&agentv1.AgentMessage{Body: &agentv1.AgentMessage_StateFileQuery{StateFileQuery: &agentv1.StateFileQuery{}}}); err != nil {
		t.Fatal(err)
	}
	eventually(t, "demande relayée à l'opérateur", uplink.session.asked)
	uplink.session.in <- application.Inbound{State: &application.RestoredState{Content: []byte("state of the run"), Valid: true}}

	chunk, err := agent.Recv()
	if err != nil || string(chunk.GetStateFile().GetChunk()) != "state of the run" || !chunk.GetStateFile().GetLast() {
		t.Fatalf("fichier rendu à nexus-agent : %v, %v", chunk, err)
	}
}

// Spec run-agent, « Fichier d'état indisponible », vue du collecteur : l'opérateur n'a pas de fichier utilisable,
// nexus-agent reçoit un refus qui le dit.
func TestAStateFileTheOperatorCannotGiveIsRefusedToTheAgent(t *testing.T) {
	uplink := newGated()
	close(uplink.open)
	c := collectorBuilt(t, uplink, true)
	agent := flow(t, c, "run-1", agentv1.Emitter_EMITTER_AGENT)
	if err := agent.Send(&agentv1.AgentMessage{Body: &agentv1.AgentMessage_StateFileQuery{StateFileQuery: &agentv1.StateFileQuery{}}}); err != nil {
		t.Fatal(err)
	}
	eventually(t, "demande relayée à l'opérateur", uplink.session.asked)
	uplink.session.in <- application.Inbound{State: &application.RestoredState{Content: []byte("x")}} // empreinte fausse

	if _, err := agent.Recv(); status.Code(err) != codes.NotFound {
		t.Fatalf("refus attendu NotFound : %v", err)
	}
}

// asked dit si la demande du fichier d'état est partie vers l'opérateur.
func (l *link) asked() bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	for _, m := range l.sent {
		if m.StateQuery {
			return true
		}
	}
	return false
}
