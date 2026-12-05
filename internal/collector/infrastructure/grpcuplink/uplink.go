// Package grpcuplink relie l'agent au plan de contrôle : un flux gRPC bidirectionnel ouvert par l'agent, en TLS mutuel.
// L'agent n'ouvre aucun port entrant.
package grpcuplink

import (
	"context"
	"crypto/tls"
	"sync"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/gplanchat/susan/internal/agentproto/mtls"
	agentv1 "github.com/gplanchat/susan/internal/agentproto/nexus/agent/v1"
	"github.com/gplanchat/susan/internal/agentproto/sequence"
	"github.com/gplanchat/susan/internal/agentproto/statefile"
	"github.com/gplanchat/susan/internal/collector/application"
)

// TLSConfigError et LoadTLS viennent du paquet partagé mtls : nexus-agent charge la même identité quand il parle à
// l'opérateur sans collecteur.
type TLSConfigError = mtls.TLSConfigError

var LoadTLS = mtls.LoadTLS

// Uplink ouvre des sessions vers le plan de contrôle.
type Uplink struct {
	address string
	creds   *mtls.Credentials
}

func New(address string, config *tls.Config) *Uplink {
	return &Uplink{address: address, creds: mtls.New(config)}
}

// Connect ouvre le flux. Un certificat du plan de contrôle non reconnu rend une CertificateError (définitive) ;
// toute autre panne rend une erreur ordinaire, que l'agent retente.
func (u *Uplink) Connect(ctx context.Context) (application.Session, error) {
	conn, err := grpc.NewClient(u.address, grpc.WithTransportCredentials(u.creds))
	if err != nil {
		return nil, err
	}
	stream, err := agentv1.NewControlPlaneClient(conn).Connect(ctx)
	if err != nil {
		conn.Close()
		if cause := u.creds.Take(); cause != nil {
			return nil, &application.CertificateError{Cause: cause}
		}
		return nil, err
	}
	return &session{conn: conn, stream: stream}, nil
}

type session struct {
	conn   *grpc.ClientConn
	stream agentv1.ControlPlane_ConnectClient
	sendMu sync.Mutex
	upload statefile.Assembler // morceaux du fichier d'état demandé pour une reprise
}

func (s *session) Send(m application.Outbound) error {
	s.sendMu.Lock()
	defer s.sendMu.Unlock()
	if m.State != nil {
		for _, chunk := range stateMessages(m.State) {
			if err := s.stream.Send(chunk); err != nil {
				return err
			}
		}
		return nil
	}
	return s.stream.Send(toProto(m))
}

var wireOf = map[application.Emitter]agentv1.Emitter{
	application.EmitterAgent: agentv1.Emitter_EMITTER_AGENT, application.EmitterPlugin: agentv1.Emitter_EMITTER_PLUGIN,
}

// stateMessages rend les morceaux d'un fichier d'état, tous sous le numéro de sa référence. Un fichier qui ne correspond
// plus à sa référence part comme un seul morceau vide, sans empreinte : l'opérateur n'y trouve pas le contenu annoncé,
// écarte le fichier et acquitte le numéro. C'est l'écart signalé.
func stateMessages(up *application.StateUpload) []*agentv1.AgentMessage {
	wrap := func(chunk *agentv1.StateFile) *agentv1.AgentMessage {
		chunk.Seq, chunk.ExecutionId = up.Seq, up.ExecutionID
		return &agentv1.AgentMessage{Origin: wireOf[up.Origin], Body: &agentv1.AgentMessage_StateFile{StateFile: chunk}}
	}
	if !up.Valid {
		return []*agentv1.AgentMessage{wrap(&agentv1.StateFile{Size: up.Size, Last: true})}
	}
	var out []*agentv1.AgentMessage
	_ = statefile.Chunks(up.Content, func(chunk *agentv1.StateFile) error { // la fonction donnée ne rend pas d'erreur
		out = append(out, wrap(chunk))
		return nil
	})
	return out
}

func (s *session) Receive() (application.Inbound, error) {
	msg, err := s.stream.Recv()
	if err != nil {
		if status.Code(err) == codes.NotFound { // l'opérateur ne détient pas le fichier d'état demandé
			return application.Inbound{}, &application.StateMissing{Cause: err}
		}
		return application.Inbound{}, err
	}
	switch {
	case msg.GetStateFile() != nil:
		file := s.upload.Add(msg.GetStateFile())
		if file == nil {
			return application.Inbound{}, nil // un morceau qui n'est pas le dernier
		}
		return application.Inbound{State: &application.RestoredState{Content: file.Content, Valid: file.Valid}}, nil
	case msg.GetCancel() != nil:
		return application.Inbound{Cancel: true}, nil
	case msg.GetAck() != nil:
		seq := msg.GetAck().GetSeq()
		return application.Inbound{Ack: &seq}, nil
	case msg.GetResend() != nil:
		after := msg.GetResend().GetAfterSeq()
		return application.Inbound{Resend: &after}, nil
	}
	return application.Inbound{}, nil
}

func (s *session) Close() error {
	_ = s.stream.CloseSend() // la fermeture de la connexion qui suit libère le flux dans tous les cas
	return s.conn.Close()
}

// relayed rend le message d'un émetteur du pod sous le numéro du collecteur. L'émetteur d'origine est déjà dans le message.
func relayed(r *application.Relayed) *agentv1.AgentMessage {
	msg := &agentv1.AgentMessage{}
	if err := proto.Unmarshal(r.Payload, msg); err != nil {
		return &agentv1.AgentMessage{} // le journal ne rend que ce qu'il a su écrire
	}
	sequence.Set(msg, r.Seq) // une perte relayée garde la plage de son émetteur
	return msg
}

func toProto(m application.Outbound) *agentv1.AgentMessage {
	switch {
	case m.StateQuery:
		return &agentv1.AgentMessage{Body: &agentv1.AgentMessage_StateFileQuery{StateFileQuery: &agentv1.StateFileQuery{}}}
	case m.Relayed != nil:
		return relayed(m.Relayed)
	case m.Hello != nil:
		h := m.Hello
		return &agentv1.AgentMessage{Body: &agentv1.AgentMessage_Hello{Hello: &agentv1.Hello{RunId: h.RunID, Token: h.Token, AgentVersion: h.AgentVersion, ResumeAfterSeq: h.ResumeAfterSeq, Emitter: agentv1.Emitter_EMITTER_COLLECTOR}}}
	case m.Lost != nil:
		return &agentv1.AgentMessage{Body: &agentv1.AgentMessage_Lost{Lost: &agentv1.Lost{FirstSeq: m.Lost.First, LastSeq: m.Lost.Last}}}
	case m.Heartbeat != nil:
		return &agentv1.AgentMessage{Body: &agentv1.AgentMessage_Heartbeat{Heartbeat: &agentv1.Heartbeat{At: timestamppb.New(*m.Heartbeat)}}}
	}
	return &agentv1.AgentMessage{}
}
