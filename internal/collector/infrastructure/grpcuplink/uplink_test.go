package grpcuplink_test

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"math/big"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"

	agentv1 "github.com/gplanchat/susan/internal/agentproto/nexus/agent/v1"
	"github.com/gplanchat/susan/internal/agentproto/statefile"
	"github.com/gplanchat/susan/internal/collector/application"
	"github.com/gplanchat/susan/internal/collector/infrastructure/grpcuplink"
)

// pki est une autorité jetable qui signe des certificats d'essai.
type pki struct {
	cert *x509.Certificate
	key  *ecdsa.PrivateKey
	pem  []byte
}

func newCA(t *testing.T, name string) *pki {
	t.Helper()
	key, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	tpl := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: name}, NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour), IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign}
	der, err := x509.CreateCertificate(rand.Reader, tpl, tpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	cert, _ := x509.ParseCertificate(der)
	return &pki{cert: cert, key: key, pem: pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})}
}

// issue signe un certificat valable pour 127.0.0.1, pour un serveur ou un client.
func (ca *pki) issue(t *testing.T, name string, usage x509.ExtKeyUsage) (certPEM, keyPEM []byte) {
	t.Helper()
	key, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	tpl := &x509.Certificate{SerialNumber: big.NewInt(time.Now().UnixNano()), Subject: pkix.Name{CommonName: name}, NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour), KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{usage}, IPAddresses: []net.IP{net.ParseIP("127.0.0.1")}}
	der, err := x509.CreateCertificate(rand.Reader, tpl, ca.cert, &key.PublicKey, ca.key)
	if err != nil {
		t.Fatal(err)
	}
	keyDER, _ := x509.MarshalECPrivateKey(key)
	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER})
}

// controlPlane est un faux plan de contrôle : il acquitte les événements et garde ce qu'il reçoit.
type controlPlane struct {
	agentv1.UnimplementedControlPlaneServer
	got    chan *agentv1.AgentMessage
	cancel chan struct{}
}

func (c *controlPlane) Connect(stream agentv1.ControlPlane_ConnectServer) error {
	go func() {
		<-c.cancel
		_ = stream.Send(&agentv1.ControlMessage{Body: &agentv1.ControlMessage_Cancel{Cancel: &agentv1.Cancel{Reason: "demandée"}}})
	}()
	for {
		msg, err := stream.Recv()
		if err != nil {
			return err
		}
		c.got <- msg
		if e := msg.GetEvent(); e != nil {
			if err := stream.Send(&agentv1.ControlMessage{Body: &agentv1.ControlMessage_Ack{Ack: &agentv1.Ack{Seq: e.GetSeq()}}}); err != nil {
				return err
			}
		}
	}
}

// serve démarre le plan de contrôle en TLS mutuel : serverCA signe son certificat, clientCA les clients acceptés.
func serve(t *testing.T, serverCA, clientCA *pki) (addr string, cp *controlPlane) {
	t.Helper()
	certPEM, keyPEM := serverCA.issue(t, "plan-de-controle", x509.ExtKeyUsageServerAuth)
	pair, err := tls.X509KeyPair(certPEM, keyPEM)
	if err != nil {
		t.Fatal(err)
	}
	pool := x509.NewCertPool()
	pool.AppendCertsFromPEM(clientCA.pem)
	creds := credentials.NewTLS(&tls.Config{Certificates: []tls.Certificate{pair}, ClientCAs: pool, ClientAuth: tls.RequireAndVerifyClientCert, MinVersion: tls.VersionTLS13})
	lis, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	server := grpc.NewServer(grpc.Creds(creds))
	cp = &controlPlane{got: make(chan *agentv1.AgentMessage, 16), cancel: make(chan struct{})}
	agentv1.RegisterControlPlaneServer(server, cp)
	go func() { _ = server.Serve(lis) }()
	t.Cleanup(server.Stop)
	return lis.Addr().String(), cp
}

func writeFiles(t *testing.T, ca *pki, caForClient *pki) (certFile, keyFile, caFile string) {
	t.Helper()
	dir := t.TempDir()
	certPEM, keyPEM := caForClient.issue(t, "nexus-collector", x509.ExtKeyUsageClientAuth)
	certFile, keyFile, caFile = filepath.Join(dir, "tls.crt"), filepath.Join(dir, "tls.key"), filepath.Join(dir, "ca.crt")
	for path, content := range map[string][]byte{certFile: certPEM, keyFile: keyPEM, caFile: ca.pem} {
		if err := os.WriteFile(path, content, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return
}

func recv(t *testing.T, cp *controlPlane) *agentv1.AgentMessage {
	t.Helper()
	select {
	case m := <-cp.got:
		return m
	case <-time.After(3 * time.Second):
		t.Fatal("le plan de contrôle n'a rien reçu")
		return nil
	}
}

func TestAnAgentWithAValidCertificateSpeaksTheProtocol(t *testing.T) {
	ca := newCA(t, "ca")
	addr, cp := serve(t, ca, ca)
	cert, key, caFile := writeFiles(t, ca, ca)
	tlsConfig, err := grpcuplink.LoadTLS(cert, key, caFile)
	if err != nil {
		t.Fatal(err)
	}
	session, err := grpcuplink.New(addr, tlsConfig).Connect(context.Background())
	if err != nil {
		t.Fatalf("connexion : %v", err)
	}
	defer session.Close()

	if err := session.Send(application.Outbound{Hello: &application.Hello{RunID: "r1", Token: "jeton", AgentVersion: "0.1", ResumeAfterSeq: 4}}); err != nil {
		t.Fatal(err)
	}
	relayed, err := proto.Marshal(&agentv1.AgentMessage{Origin: agentv1.Emitter_EMITTER_PLUGIN, Body: &agentv1.AgentMessage_Event{Event: &agentv1.Event{Seq: 2, Step: "red", Status: agentv1.StepStatus_STEP_STATUS_COMPLETED}}})
	if err != nil {
		t.Fatal(err)
	}
	if err := session.Send(application.Outbound{Relayed: &application.Relayed{Origin: application.EmitterPlugin, Seq: 5, Payload: relayed}}); err != nil {
		t.Fatal(err)
	}

	hello := recv(t, cp).GetHello()
	if hello.GetRunId() != "r1" || hello.GetToken() != "jeton" || hello.GetResumeAfterSeq() != 4 || hello.GetEmitter() != agentv1.Emitter_EMITTER_COLLECTOR {
		t.Fatalf("Hello altéré : %v", hello)
	}
	msg := recv(t, cp)
	if event := msg.GetEvent(); event.GetSeq() != 5 || event.GetStep() != "red" || msg.GetOrigin() != agentv1.Emitter_EMITTER_PLUGIN {
		t.Fatalf("message relayé altéré : %v", msg)
	}
	in, err := session.Receive()
	if err != nil || in.Ack == nil || *in.Ack != 5 {
		t.Fatalf("attendu l'acquittement 5, reçu %+v (%v)", in, err)
	}
}

func TestACancelFromTheControlPlaneReachesTheAgent(t *testing.T) {
	ca := newCA(t, "ca")
	addr, cp := serve(t, ca, ca)
	cert, key, caFile := writeFiles(t, ca, ca)
	tlsConfig, _ := grpcuplink.LoadTLS(cert, key, caFile)
	session, err := grpcuplink.New(addr, tlsConfig).Connect(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()
	close(cp.cancel)

	in, err := session.Receive()
	if err != nil || !in.Cancel {
		t.Fatalf("attendu l'annulation, reçu %+v (%v)", in, err)
	}
}

func TestAnUntrustedServerCertificateIsADefinitiveError(t *testing.T) {
	serverCA, agentCA := newCA(t, "autorite-du-serveur"), newCA(t, "autorite-de-l-agent")
	addr, cp := serve(t, serverCA, agentCA) // le serveur est signé par une autorité que l'agent ne connaît pas
	cert, key, caFile := writeFiles(t, agentCA, agentCA)
	tlsConfig, _ := grpcuplink.LoadTLS(cert, key, caFile)

	session, err := grpcuplink.New(addr, tlsConfig).Connect(context.Background())

	var certErr *application.CertificateError
	if !errors.As(err, &certErr) || errors.Unwrap(certErr) == nil {
		t.Fatalf("attendu CertificateError portant sa cause, reçu session=%v err=%v", session, err)
	}
	select {
	case m := <-cp.got:
		t.Fatalf("rien ne doit être envoyé à un serveur non reconnu, reçu %v", m)
	case <-time.After(100 * time.Millisecond):
	}
}

func TestAnUnreachableServerIsATransientError(t *testing.T) {
	ca := newCA(t, "ca")
	cert, key, caFile := writeFiles(t, ca, ca)
	tlsConfig, _ := grpcuplink.LoadTLS(cert, key, caFile)
	lis, _ := net.Listen("tcp", "127.0.0.1:0")
	addr := lis.Addr().String()
	lis.Close() // plus personne n'écoute

	_, err := grpcuplink.New(addr, tlsConfig).Connect(context.Background())

	var certErr *application.CertificateError
	if err == nil || errors.As(err, &certErr) {
		t.Fatalf("attendu une erreur transitoire, reçu %v", err)
	}
}

func TestATrustAnchorThatIsNotACertificateIsRejectedAtLoad(t *testing.T) {
	ca := newCA(t, "ca")
	cert, key, caFile := writeFiles(t, ca, ca)
	if err := os.WriteFile(caFile, []byte("pas un certificat"), 0o600); err != nil {
		t.Fatal(err)
	}

	_, err := grpcuplink.LoadTLS(cert, key, caFile)

	var bad *grpcuplink.TLSConfigError
	if !errors.As(err, &bad) || errors.Unwrap(bad) == nil && bad.Reason == "" {
		t.Fatalf("attendu TLSConfigError, reçu %v", err)
	}
}

// stateServer répond à la demande du fichier d'état : par le contenu en morceaux, ou par NotFound quand content est nil.
type stateServer struct {
	agentv1.UnimplementedControlPlaneServer
	content []byte
}

func (s *stateServer) Connect(stream agentv1.ControlPlane_ConnectServer) error {
	for {
		msg, err := stream.Recv()
		if err != nil {
			return err
		}
		if msg.GetStateFileQuery() == nil {
			continue
		}
		if s.content == nil {
			return status.Error(codes.NotFound, "The operator keeps no state file for this run.")
		}
		if err := statefile.Chunks(s.content, func(chunk *agentv1.StateFile) error {
			return stream.Send(&agentv1.ControlMessage{Body: &agentv1.ControlMessage_StateFile{StateFile: chunk}})
		}); err != nil {
			return err
		}
	}
}

func askState(t *testing.T, content []byte) (application.Inbound, error) {
	t.Helper()
	ca := newCA(t, "ca")
	certPEM, keyPEM := ca.issue(t, "plan-de-controle", x509.ExtKeyUsageServerAuth)
	pair, err := tls.X509KeyPair(certPEM, keyPEM)
	if err != nil {
		t.Fatal(err)
	}
	pool := x509.NewCertPool()
	pool.AppendCertsFromPEM(ca.pem)
	lis, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	server := grpc.NewServer(grpc.Creds(credentials.NewTLS(&tls.Config{Certificates: []tls.Certificate{pair}, ClientCAs: pool, ClientAuth: tls.RequireAndVerifyClientCert, MinVersion: tls.VersionTLS13})))
	agentv1.RegisterControlPlaneServer(server, &stateServer{content: content})
	go func() { _ = server.Serve(lis) }()
	t.Cleanup(server.Stop)
	cert, key, caFile := writeFiles(t, ca, ca)
	tlsConfig, err := grpcuplink.LoadTLS(cert, key, caFile)
	if err != nil {
		t.Fatal(err)
	}
	session, err := grpcuplink.New(lis.Addr().String(), tlsConfig).Connect(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { session.Close() })
	if err := session.Send(application.Outbound{StateQuery: true}); err != nil {
		t.Fatal(err)
	}
	for {
		in, err := session.Receive()
		if err != nil || in.State != nil {
			return in, err
		}
	}
}

// Le fichier d'état d'un run à reprendre revient de l'opérateur par morceaux, réassemblé et contrôlé.
func TestTheStateFileOfARunToResumeComesBackWholeFromTheOperator(t *testing.T) {
	content := bytes.Repeat([]byte("r"), statefile.ChunkSize+5)
	in, err := askState(t, content)
	if err != nil || !in.State.Valid || !bytes.Equal(in.State.Content, content) {
		t.Fatalf("fichier reçu : %+v, %v", in.State, err)
	}
}

func TestAnOperatorWithoutTheStateFileSaysItIsMissing(t *testing.T) {
	_, err := askState(t, nil)
	var missing *application.StateMissing
	if !errors.As(err, &missing) || errors.Unwrap(missing) == nil {
		t.Fatalf("attendu StateMissing portant sa cause, reçu %v", err)
	}
}
