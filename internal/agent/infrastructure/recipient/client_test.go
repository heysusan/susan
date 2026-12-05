package recipient_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"net"
	"path/filepath"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials"

	"github.com/gplanchat/susan/internal/agent/application"
	"github.com/gplanchat/susan/internal/agent/domain"
	"github.com/gplanchat/susan/internal/agent/infrastructure/recipient"
	"github.com/gplanchat/susan/internal/agentproto/mtls"
	"github.com/gplanchat/susan/internal/agentproto/mtls/mtlstest"
	agentv1 "github.com/gplanchat/susan/internal/agentproto/nexus/agent/v1"
	"github.com/gplanchat/susan/internal/agentproto/sequence"
	"github.com/gplanchat/susan/internal/agentproto/statefile"
)

// controlPlane est un faux destinataire : il garde ce qu'il reçoit, acquitte les messages numérotés, et envoie à la demande.
type controlPlane struct {
	agentv1.UnimplementedControlPlaneServer
	got  chan *agentv1.AgentMessage
	push chan *agentv1.ControlMessage
}

func (c *controlPlane) Connect(stream agentv1.ControlPlane_ConnectServer) error {
	go func() {
		for msg := range c.push {
			_ = stream.Send(msg) // le test lit ce qui arrive chez le client
		}
	}()
	for {
		msg, err := stream.Recv()
		if err != nil {
			return err
		}
		c.got <- msg
		if seq := sequence.Of(msg); seq > 0 {
			if err := stream.Send(&agentv1.ControlMessage{Body: &agentv1.ControlMessage_Ack{Ack: &agentv1.Ack{Seq: seq}}}); err != nil {
				return err
			}
		}
	}
}

func serve(t *testing.T, listener net.Listener, opts ...grpc.ServerOption) *controlPlane {
	t.Helper()
	server := grpc.NewServer(opts...)
	cp := &controlPlane{got: make(chan *agentv1.AgentMessage, 16), push: make(chan *agentv1.ControlMessage, 4)}
	agentv1.RegisterControlPlaneServer(server, cp)
	go func() { _ = server.Serve(listener) }()
	t.Cleanup(server.Stop)
	return cp
}

func recv(t *testing.T, cp *controlPlane) *agentv1.AgentMessage {
	t.Helper()
	select {
	case m := <-cp.got:
		return m
	case <-time.After(3 * time.Second):
		t.Fatal("le destinataire n'a rien reçu")
		return nil
	}
}

// speaks envoie le Hello, un événement et le résultat, et vérifie ce que le destinataire reçoit et répond.
func speaks(t *testing.T, client *recipient.Client, cp *controlPlane) {
	t.Helper()
	session, err := client.Connect(context.Background())
	if err != nil {
		t.Fatalf("connexion : %v", err)
	}
	defer session.Close()
	at := time.Date(2026, 11, 13, 9, 0, 0, 0, time.UTC)
	for _, m := range []application.Message{
		{Hello: &application.Hello{RunID: "r1", Token: "jeton", AgentVersion: "0.1", AwfVersion: "0.11.7", ResumeAfterSeq: 4}},
		{Seq: 5, Event: &domain.StepEvent{Step: "red", Status: domain.StepCompleted, StartedAt: at, CompletedAt: at.Add(time.Minute), Usage: &domain.Usage{TotalTokens: 99}, FailureOutput: "tail\n"}},
		{Heartbeat: &at},
		{Lost: &application.LostRange{First: 2, Last: 3}},
		{Seq: 6, Result: &domain.Result{ExitCode: 3, Signal: "SIGKILL", Cancelled: true, Push: &domain.Push{Status: domain.PushRejected, Branch: "feature/y", Commit: "ab12", Message: "fetch first"}}},
		{Seq: 7, Request: &domain.Request{QuestionID: "q1", Kind: "decision", Question: "A ou B ?", Options: []string{"A", "B"}, Recommended: "A", ResumeStep: "use"}},
		{Seq: 8, PluginAbsent: true},
	} {
		if err := session.Send(m); err != nil {
			t.Fatal(err)
		}
	}

	hello := recv(t, cp).GetHello()
	if hello.GetRunId() != "r1" || hello.GetToken() != "jeton" || hello.GetAwfVersion() != "0.11.7" || hello.GetResumeAfterSeq() != 4 || hello.GetEmitter() != agentv1.Emitter_EMITTER_AGENT {
		t.Fatalf("Hello altéré : %v", hello)
	}
	event := recv(t, cp).GetEvent()
	if event.GetSeq() != 5 || event.GetStep() != "red" || event.GetStatus() != agentv1.StepStatus_STEP_STATUS_COMPLETED || event.GetUsage().GetTotalTokens() != 99 || !event.GetCompletedAt().AsTime().Equal(at.Add(time.Minute)) || event.GetFailureOutput() != "tail\n" {
		t.Fatalf("événement altéré : %v", event)
	}
	if beat := recv(t, cp).GetHeartbeat(); beat == nil || !beat.GetAt().AsTime().Equal(at) {
		t.Fatalf("battement altéré : %v", beat)
	}
	if lost := recv(t, cp).GetLost(); lost.GetFirstSeq() != 2 || lost.GetLastSeq() != 3 || lost.GetSeq() != 0 {
		t.Fatalf("perte altérée : %v", lost)
	}
	result := recv(t, cp).GetResult()
	if p := result.GetPush(); p.GetStatus() != agentv1.PushStatus_PUSH_STATUS_REJECTED || p.GetBranch() != "feature/y" || p.GetCommit() != "ab12" || p.GetMessage() != "fetch first" {
		t.Fatalf("push altéré : %v", p)
	}
	if result.GetSeq() != 6 || result.GetExitCode() != 3 || result.GetSignal() != "SIGKILL" || !result.GetCancelled() {
		t.Fatalf("résultat altéré : %v", result)
	}
	request := recv(t, cp).GetRequest()
	if request.GetSeq() != 7 || request.GetQuestionId() != "q1" || request.GetKind() != "decision" || request.GetQuestion() != "A ou B ?" || len(request.GetOptions()) != 2 || request.GetRecommended() != "A" || request.GetResumeStep() != "use" {
		t.Fatalf("demande altérée : %v", request)
	}
	if absent := recv(t, cp).GetPluginAbsent(); absent == nil || absent.GetSeq() != 8 {
		t.Fatalf("signal « plugin absent » altéré : %v", absent)
	}
	for _, want := range []uint64{5, 6, 7, 8} {
		if in, err := session.Receive(); err != nil || in.Ack == nil || *in.Ack != want {
			t.Fatalf("attendu l'acquittement %d, reçu %+v (%v)", want, in, err)
		}
	}

	cp.push <- &agentv1.ControlMessage{Body: &agentv1.ControlMessage_Resend{Resend: &agentv1.Resend{AfterSeq: 4}}}
	if in, err := session.Receive(); err != nil || in.Resend == nil || *in.Resend != 4 {
		t.Fatalf("attendu la demande de renvoi après 4, reçu %+v (%v)", in, err)
	}
	cp.push <- &agentv1.ControlMessage{Body: &agentv1.ControlMessage_Cancel{Cancel: &agentv1.Cancel{Reason: "demandée"}}}
	if in, err := session.Receive(); err != nil || !in.Cancel {
		t.Fatalf("attendu l'annulation, reçu %+v (%v)", in, err)
	}
	if err := session.Send(application.Message{DeliveryQuery: true}); err != nil {
		t.Fatal(err)
	}
	if recv(t, cp).GetDeliveryQuery() == nil {
		t.Fatal("le destinataire n'a pas reçu la demande de livraison")
	}
	for _, complete := range []bool{false, true} {
		cp.push <- &agentv1.ControlMessage{Body: &agentv1.ControlMessage_Delivered{Delivered: &agentv1.Delivered{Complete: complete}}}
		if in, err := session.Receive(); err != nil || in.Delivered == nil || *in.Delivered != complete {
			t.Fatalf("attendu l'état de livraison %v, reçu %+v (%v)", complete, in, err)
		}
	}
	cp.push <- &agentv1.ControlMessage{Body: &agentv1.ControlMessage_Pause{Pause: &agentv1.Pause{}}}
	if in, err := session.Receive(); err != nil || !in.Pause {
		t.Fatalf("attendu la pause, reçu %+v (%v)", in, err)
	}
	cp.push <- &agentv1.ControlMessage{Body: &agentv1.ControlMessage_Resume{Resume: &agentv1.Resume{}}}
	if in, err := session.Receive(); err != nil || !in.Resume {
		t.Fatalf("attendu la relance, reçu %+v (%v)", in, err)
	}
}

// Spec run-agent, « Configuration avec collecteur » : l'agent remet ses messages sur la socket du pod, sans chiffrement
// ni identité, et n'ouvre aucune connexion vers le réseau.
func TestTheAgentSpeaksToTheCollectorOnThePodSocket(t *testing.T) {
	path := filepath.Join(t.TempDir(), "collector.sock")
	listener, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	speaks(t, recipient.Socket(path), serve(t, listener))
}

func operator(t *testing.T, serverCA, clientCA *mtlstest.CA) (string, *controlPlane) {
	t.Helper()
	certPEM, keyPEM := serverCA.Issue(t, "nexus-operator", x509.ExtKeyUsageServerAuth)
	pair, err := tls.X509KeyPair(certPEM, keyPEM)
	if err != nil {
		t.Fatal(err)
	}
	pool := x509.NewCertPool()
	pool.AppendCertsFromPEM(clientCA.PEM)
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	creds := credentials.NewTLS(&tls.Config{Certificates: []tls.Certificate{pair}, ClientCAs: pool, ClientAuth: tls.RequireAndVerifyClientCert, MinVersion: tls.VersionTLS13})
	return listener.Addr().String(), serve(t, listener, grpc.Creds(creds))
}

func identity(t *testing.T, ca, trusted *mtlstest.CA) *tls.Config {
	t.Helper()
	config, err := mtls.LoadTLS(ca.ClientFiles(t, "nexus-agent", trusted))
	if err != nil {
		t.Fatal(err)
	}
	return config
}

// Spec run-agent, « Configuration sans collecteur » : l'agent remet les mêmes messages à l'opérateur, avec l'identité qui
// l'y authentifie.
func TestTheAgentSpeaksTheSameMessagesToTheOperatorInMutualTLS(t *testing.T) {
	ca := mtlstest.NewCA(t, "ca")
	address, cp := operator(t, ca, ca)
	speaks(t, recipient.Operator(address, identity(t, ca, ca)), cp)
}

func TestAnOperatorWithAnUntrustedCertificateIsRefusedForGood(t *testing.T) {
	serverCA, agentCA := mtlstest.NewCA(t, "autorite-de-l-operateur"), mtlstest.NewCA(t, "autorite-de-l-agent")
	address, cp := operator(t, serverCA, agentCA) // l'opérateur est signé par une autorité que l'agent ne connaît pas

	_, err := recipient.Operator(address, identity(t, agentCA, agentCA)).Connect(context.Background())

	var refused *application.RecipientRefused
	if !errors.As(err, &refused) || errors.Unwrap(refused) == nil {
		t.Fatalf("attendu RecipientRefused portant sa cause, reçu %v", err)
	}
	select {
	case m := <-cp.got:
		t.Fatalf("rien ne doit être envoyé à un opérateur non reconnu, reçu %v", m)
	case <-time.After(100 * time.Millisecond):
	}
}

// Un destinataire absent est une panne ordinaire, que l'agent retente pendant son délai de démarrage.
func TestAnAbsentRecipientIsATransientError(t *testing.T) {
	ca := mtlstest.NewCA(t, "ca")
	listener, _ := net.Listen("tcp", "127.0.0.1:0")
	address := listener.Addr().String()
	listener.Close() // plus personne n'écoute
	for name, client := range map[string]*recipient.Client{
		"socket absente":        recipient.Socket(filepath.Join(t.TempDir(), "absente.sock")),
		"opérateur injoignable": recipient.Operator(address, identity(t, ca, ca)),
	} {
		_, err := client.Connect(context.Background())
		var refused *application.RecipientRefused
		if err == nil || errors.As(err, &refused) {
			t.Errorf("%s : attendu une erreur transitoire, reçu %v", name, err)
		}
	}
}

// Le fichier d'état d'un run suspendu part par son chemin vers le collecteur, qui le lit lui-même, et par morceaux vers
// l'opérateur.
func TestAStateFileGoesByItsPathToTheCollectorAndInChunksToTheOperator(t *testing.T) {
	content := bytes.Repeat([]byte("s"), statefile.ChunkSize+9)
	sum := sha256.Sum256(content)
	file := &application.StateFile{ExecutionID: "exec-1", Path: "/states/exec-1.json", Content: content}

	path := filepath.Join(t.TempDir(), "collector.sock")
	listener, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	local := serve(t, listener)
	session, err := recipient.Socket(path).Connect(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()
	if err := session.Send(application.Message{Seq: 3, State: file}); err != nil {
		t.Fatal(err)
	}
	ref := recv(t, local).GetStateFile()
	if ref.GetSeq() != 3 || ref.GetPath() != file.Path || ref.GetSize() != uint64(len(content)) || !bytes.Equal(ref.GetSha256(), sum[:]) || len(ref.GetChunk()) != 0 || ref.GetExecutionId() != "exec-1" {
		t.Fatalf("référence remise au collecteur : %v", ref)
	}

	ca := mtlstest.NewCA(t, "ca")
	address, remote := operator(t, ca, ca)
	direct, err := recipient.Operator(address, identity(t, ca, ca)).Connect(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer direct.Close()
	if err := direct.Send(application.Message{Seq: 3, State: file}); err != nil {
		t.Fatal(err)
	}
	var assembler statefile.Assembler
	var whole *statefile.File
	for i := 0; i < 2; i++ {
		chunk := recv(t, remote).GetStateFile()
		if chunk.GetPath() != "" || chunk.GetSeq() != 3 {
			t.Fatalf("morceau remis à l'opérateur : chemin %q, numéro %d", chunk.GetPath(), chunk.GetSeq())
		}
		whole = assembler.Add(chunk)
	}
	if whole == nil || !whole.Valid || !bytes.Equal(whole.Content, content) || whole.ExecutionID != "exec-1" {
		t.Fatalf("fichier réassemblé chez l'opérateur : %+v", whole)
	}
}

// Pour une reprise, l'agent demande le fichier d'état et le reçoit par morceaux, réassemblé et contrôlé.
func TestTheStateFileOfARunToResumeComesBackWhole(t *testing.T) {
	content := bytes.Repeat([]byte("r"), statefile.ChunkSize+5)
	path := filepath.Join(t.TempDir(), "collector.sock")
	listener, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	cp := serve(t, listener)
	session, err := recipient.Socket(path).Connect(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()
	if err := session.Send(application.Message{StateQuery: true}); err != nil {
		t.Fatal(err)
	}
	if recv(t, cp).GetStateFileQuery() == nil {
		t.Fatal("le destinataire n'a pas reçu la demande du fichier d'état")
	}
	if err := statefile.Chunks(content, func(chunk *agentv1.StateFile) error {
		cp.push <- &agentv1.ControlMessage{Body: &agentv1.ControlMessage_StateFile{StateFile: chunk}}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	for {
		in, err := session.Receive()
		if err != nil {
			t.Fatal(err)
		}
		if in.State != nil {
			if !in.State.Valid || !bytes.Equal(in.State.Content, content) {
				t.Fatalf("fichier reçu : valide %v, %d octets", in.State.Valid, len(in.State.Content))
			}
			return
		}
	}
}

// nexus-plugin parle par le même client : il s'annonce comme plugin et rapporte les jetons d'une étape.
func TestThePluginSaysWhoItIsAndReportsTheTokensOfAStep(t *testing.T) {
	path := filepath.Join(t.TempDir(), "collector.sock")
	listener, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	cp := serve(t, listener)
	session, err := recipient.Socket(path).AsPlugin().Connect(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()
	for _, m := range []application.Message{
		{Hello: &application.Hello{RunID: "r1"}},
		{Seq: 1, Usage: &application.UsageReport{Step: "green", Usage: domain.Usage{Provider: "claude", Model: "haiku", TotalTokens: 39153, OutputTokens: 39153}}},
	} {
		if err := session.Send(m); err != nil {
			t.Fatal(err)
		}
	}
	if hello := recv(t, cp).GetHello(); hello.GetEmitter() != agentv1.Emitter_EMITTER_PLUGIN || hello.GetRunId() != "r1" {
		t.Fatalf("Hello du plugin : %v", hello)
	}
	report := recv(t, cp).GetUsageReport()
	if report.GetSeq() != 1 || report.GetStep() != "green" || report.GetUsage().GetTotalTokens() != 39153 || report.GetUsage().GetModel() != "haiku" {
		t.Fatalf("jetons rapportés : %v", report)
	}
}

// Spec run-agent, « Opérateur en clair sous Docker Compose » : les mêmes messages, sur un flux sans TLS.
func TestTheAgentSpeaksTheSameMessagesToAnOperatorInClear(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	cp := serve(t, listener)
	speaks(t, recipient.OperatorInClear(listener.Addr().String()), cp)
}
