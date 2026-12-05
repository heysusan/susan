// Package recipient est le client du service ControlPlane de nexus-agent. Son destinataire se règle : nexus-collector sur
// la socket Unix du pod, sans chiffrement ni identité, ou nexus-operator en TLS mutuel. Les messages sont les mêmes.
package recipient

import (
	"context"
	"crypto/sha256"
	"crypto/tls"
	"sync"

	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/gplanchat/susan/internal/agent/application"
	"github.com/gplanchat/susan/internal/agent/domain"
	"github.com/gplanchat/susan/internal/agentproto/mtls"
	agentv1 "github.com/gplanchat/susan/internal/agentproto/nexus/agent/v1"
	"github.com/gplanchat/susan/internal/agentproto/statefile"
)

// Client ouvre des flux vers le destinataire.
type Client struct {
	target string
	creds  credentials.TransportCredentials
	tls    *mtls.Credentials // nil pour la socket du pod
	local  bool              // le destinataire partage le système de fichiers de l'agent : un fichier d'état part par son chemin
	plugin bool              // le flux est celui de nexus-plugin, qui s'annonce comme tel dans son Hello
}

// AsPlugin rend le même client pour nexus-plugin : mêmes messages, même destinataire, un autre émetteur dans le Hello.
func (c *Client) AsPlugin() *Client {
	plugin := *c
	plugin.plugin = true
	return &plugin
}

// Socket règle le destinataire sur nexus-collector : la socket Unix du pod. Aucune connexion ne part vers le réseau.
func Socket(path string) *Client {
	return &Client{target: "unix://" + path, creds: insecure.NewCredentials(), local: true}
}

// Operator règle le destinataire sur nexus-operator, en TLS mutuel : la configuration sans collecteur.
func Operator(address string, config *tls.Config) *Client {
	creds := mtls.New(config)
	return &Client{target: address, creds: creds, tls: creds}
}

// OperatorInClear règle le destinataire sur nexus-operator, sans TLS : le jeton du run, dans le Hello, authentifie l'agent.
// C'est la configuration du moteur docker sous Docker Compose, dont le réseau ne quitte pas le poste.
func OperatorInClear(address string) *Client {
	return &Client{target: address, creds: insecure.NewCredentials()}
}

var _ application.Recipient = (*Client)(nil)

// Connect ouvre un flux. Un certificat de l'opérateur non reconnu rend RecipientRefused, définitive ; toute autre panne
// rend une erreur ordinaire, que l'agent retente.
func (c *Client) Connect(ctx context.Context) (application.Session, error) {
	conn, err := grpc.NewClient(c.target, grpc.WithTransportCredentials(c.creds))
	if err != nil {
		return nil, err
	}
	stream, err := agentv1.NewControlPlaneClient(conn).Connect(ctx)
	if err != nil {
		_ = conn.Close() // le flux n'a pas pu s'ouvrir
		if c.tls != nil {
			if cause := c.tls.Take(); cause != nil {
				return nil, &application.RecipientRefused{Cause: cause}
			}
		}
		return nil, err
	}
	return &session{conn: conn, stream: stream, local: c.local, plugin: c.plugin}, nil
}

type session struct {
	conn   *grpc.ClientConn
	stream agentv1.ControlPlane_ConnectClient
	sendMu sync.Mutex
	local  bool
	plugin bool
	upload statefile.Assembler // morceaux du fichier d'état demandé pour une reprise
}

func (s *session) Send(m application.Message) error {
	s.sendMu.Lock()
	defer s.sendMu.Unlock()
	if m.State != nil {
		return s.sendState(m.Seq, m.State)
	}
	msg := toProto(m)
	if hello := msg.GetHello(); hello != nil && s.plugin {
		hello.Emitter = agentv1.Emitter_EMITTER_PLUGIN
	}
	return s.stream.Send(msg)
}

// sendState remet le fichier d'état d'un run suspendu. À nexus-collector, dans le même pod, il n'en donne que la
// référence : chemin, taille, empreinte. À nexus-operator, le contenu part par morceaux.
func (s *session) sendState(seq uint64, file *application.StateFile) error {
	wrap := func(chunk *agentv1.StateFile) error {
		chunk.Seq, chunk.ExecutionId = seq, file.ExecutionID
		return s.stream.Send(&agentv1.AgentMessage{Body: &agentv1.AgentMessage_StateFile{StateFile: chunk}})
	}
	if s.local {
		sum := sha256.Sum256(file.Content)
		return wrap(&agentv1.StateFile{Path: file.Path, Size: uint64(len(file.Content)), Sha256: sum[:]})
	}
	return statefile.Chunks(file.Content, wrap)
}

func (s *session) Receive() (application.Inbound, error) {
	msg, err := s.stream.Recv()
	if err != nil {
		return application.Inbound{}, err
	}
	switch {
	case msg.GetStateFile() != nil:
		file := s.upload.Add(msg.GetStateFile())
		if file == nil {
			return application.Inbound{}, nil // un morceau qui n'est pas le dernier
		}
		return application.Inbound{State: &application.RestoredState{Content: file.Content, Valid: file.Valid}}, nil
	case msg.GetAck() != nil:
		seq := msg.GetAck().GetSeq()
		return application.Inbound{Ack: &seq}, nil
	case msg.GetResend() != nil:
		after := msg.GetResend().GetAfterSeq()
		return application.Inbound{Resend: &after}, nil
	case msg.GetCancel() != nil:
		return application.Inbound{Cancel: true}, nil
	case msg.GetDelivered() != nil:
		complete := msg.GetDelivered().GetComplete()
		return application.Inbound{Delivered: &complete}, nil
	case msg.GetPause() != nil:
		return application.Inbound{Pause: true}, nil
	case msg.GetResume() != nil:
		return application.Inbound{Resume: true}, nil
	}
	return application.Inbound{}, nil
}

func (s *session) Close() error {
	_ = s.stream.CloseSend() // la fermeture de la connexion qui suit libère le flux dans tous les cas
	return s.conn.Close()
}

func toProto(m application.Message) *agentv1.AgentMessage {
	switch {
	case m.Hello != nil:
		h := m.Hello
		return &agentv1.AgentMessage{Body: &agentv1.AgentMessage_Hello{Hello: &agentv1.Hello{
			RunId: h.RunID, Token: h.Token, AgentVersion: h.AgentVersion, AwfVersion: h.AwfVersion, ResumeAfterSeq: h.ResumeAfterSeq, Emitter: agentv1.Emitter_EMITTER_AGENT,
		}}}
	case m.Heartbeat != nil:
		return &agentv1.AgentMessage{Body: &agentv1.AgentMessage_Heartbeat{Heartbeat: &agentv1.Heartbeat{At: timestamppb.New(*m.Heartbeat)}}}
	case m.Lost != nil:
		return &agentv1.AgentMessage{Body: &agentv1.AgentMessage_Lost{Lost: &agentv1.Lost{FirstSeq: m.Lost.First, LastSeq: m.Lost.Last}}}
	case m.Event != nil:
		return &agentv1.AgentMessage{Body: &agentv1.AgentMessage_Event{Event: eventToProto(m.Seq, *m.Event)}}
	case m.Request != nil:
		r := m.Request
		return &agentv1.AgentMessage{Body: &agentv1.AgentMessage_Request{Request: &agentv1.Request{
			Seq: m.Seq, QuestionId: r.QuestionID, Kind: r.Kind, Question: r.Question, Options: r.Options, Recommended: r.Recommended, ResumeStep: r.ResumeStep,
		}}}
	case m.Usage != nil:
		u := m.Usage.Usage
		return &agentv1.AgentMessage{Body: &agentv1.AgentMessage_UsageReport{UsageReport: &agentv1.UsageReport{Seq: m.Seq, Step: m.Usage.Step, Usage: &agentv1.Usage{
			Provider: u.Provider, Model: u.Model, TotalTokens: u.TotalTokens, BreakdownKnown: u.BreakdownKnown, InputTokens: u.InputTokens, OutputTokens: u.OutputTokens, CacheTokens: u.CacheTokens,
		}}}}
	case m.DeliveryQuery:
		return &agentv1.AgentMessage{Body: &agentv1.AgentMessage_DeliveryQuery{DeliveryQuery: &agentv1.DeliveryQuery{}}}
	case m.StateQuery:
		return &agentv1.AgentMessage{Body: &agentv1.AgentMessage_StateFileQuery{StateFileQuery: &agentv1.StateFileQuery{}}}
	case m.PluginAbsent:
		return &agentv1.AgentMessage{Body: &agentv1.AgentMessage_PluginAbsent{PluginAbsent: &agentv1.PluginAbsent{Seq: m.Seq}}}
	case m.Result != nil:
		r := m.Result
		out := &agentv1.Result{Seq: m.Seq, ExitCode: int32(r.ExitCode), Signal: r.Signal, Cancelled: r.Cancelled} // #nosec G115 -- les codes de sortie tiennent dans un int32
		if p := r.Push; p != nil {
			out.Push = &agentv1.Push{Status: pushStatuses[p.Status], Branch: p.Branch, Commit: p.Commit, Message: p.Message}
		}
		return &agentv1.AgentMessage{Body: &agentv1.AgentMessage_Result{Result: out}}
	}
	return &agentv1.AgentMessage{}
}

func eventToProto(seq uint64, e domain.StepEvent) *agentv1.Event {
	out := &agentv1.Event{Seq: seq, Step: e.Step, Status: statuses[e.Status], FailureOutput: e.FailureOutput}
	if !e.StartedAt.IsZero() {
		out.StartedAt = timestamppb.New(e.StartedAt)
	}
	if !e.CompletedAt.IsZero() {
		out.CompletedAt = timestamppb.New(e.CompletedAt)
	}
	if u := e.Usage; u != nil {
		out.Usage = &agentv1.Usage{Provider: u.Provider, Model: u.Model, TotalTokens: u.TotalTokens, BreakdownKnown: u.BreakdownKnown, InputTokens: u.InputTokens, OutputTokens: u.OutputTokens, CacheTokens: u.CacheTokens}
	}
	return out
}

var pushStatuses = map[domain.PushStatus]agentv1.PushStatus{
	domain.PushPushed:        agentv1.PushStatus_PUSH_STATUS_PUSHED,
	domain.PushUnchanged:     agentv1.PushStatus_PUSH_STATUS_UNCHANGED,
	domain.PushDefaultBranch: agentv1.PushStatus_PUSH_STATUS_DEFAULT_BRANCH,
	domain.PushDetached:      agentv1.PushStatus_PUSH_STATUS_DETACHED,
	domain.PushRejected:      agentv1.PushStatus_PUSH_STATUS_REJECTED,
	domain.PushFailed:        agentv1.PushStatus_PUSH_STATUS_FAILED,
}

var statuses = map[domain.StepStatus]agentv1.StepStatus{
	domain.StepRunning:   agentv1.StepStatus_STEP_STATUS_RUNNING,
	domain.StepCompleted: agentv1.StepStatus_STEP_STATUS_COMPLETED,
	domain.StepFailed:    agentv1.StepStatus_STEP_STATUS_FAILED,
}
