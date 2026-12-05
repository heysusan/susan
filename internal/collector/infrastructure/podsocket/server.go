// Package podsocket sert le service ControlPlane aux émetteurs du pod (nexus-agent et nexus-plugin) sur une socket Unix.
// Le collecteur n'écoute sur aucune interface réseau : le pod est la frontière de confiance, la socket n'est ni chiffrée
// ni authentifiée.
package podsocket

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"sync"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"

	agentv1 "github.com/gplanchat/susan/internal/agentproto/nexus/agent/v1"
	"github.com/gplanchat/susan/internal/agentproto/sequence"
	"github.com/gplanchat/susan/internal/agentproto/statefile"
	"github.com/gplanchat/susan/internal/collector/application"
)

// Intake est le collecteur vu de la socket : il accueille un émetteur, prend ses messages et dit où en est la livraison.
type Intake interface {
	Greet(origin application.Emitter, resumeAfter uint64)
	Receive(application.Relayed) (application.Receipt, error)
	Delivered() bool
	// Alive note que nexus-agent signale que le run vit.
	Alive()
}

// StateFiles rend le fichier d'état du run à reprendre ; application.StateMissing dit qu'il n'y en a pas.
type StateFiles interface {
	Fetch(ctx context.Context) ([]byte, error)
}

// ListenFailed signale que la socket du pod n'a pas pu être ouverte ; la cause est chaînée.
type ListenFailed struct{ Cause error }

func (e *ListenFailed) Error() string { return "la socket du collecteur n'a pas pu être ouverte" }
func (e *ListenFailed) Unwrap() error { return e.Cause }

// askAgainAfter est le délai avant de redemander les mêmes messages manquants.
const askAgainAfter = time.Second

// deliveryPoll est la période à laquelle une livraison incomplète est relue.
const deliveryPoll = 100 * time.Millisecond

type stream = grpc.BidiStreamingServer[agentv1.AgentMessage, agentv1.ControlMessage]

// session est le flux d'un émetteur. Un flux accepte un envoi à la fois.
type session struct {
	mu sync.Mutex
	s  stream
	// askedAfter et askedAt retiennent la dernière demande de renvoi : une rafale de messages en avance n'en produit qu'une.
	asked      bool
	askedAfter uint64
	askedAt    time.Time
	upload     statefile.Assembler
}

func (s *session) send(msg *agentv1.ControlMessage) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.s.Send(msg)
}

// Server est le service ControlPlane du pod. Il porte aussi vers nexus-agent l'annulation, la pause et la relance.
type Server struct {
	agentv1.UnimplementedControlPlaneServer
	run    string
	intake Intake
	states StateFiles // nil : aucun fichier d'état à rendre
	spool  string
	log    *slog.Logger

	mu       sync.Mutex
	sessions map[application.Emitter]*session
}

// NewServer prépare le service pour le run. spool est le dossier où un fichier d'état reçu par morceaux est posé : le
// journal n'en garde que la référence. Bind lui donne le collecteur avant le premier flux.
func NewServer(run, spool string, log *slog.Logger) *Server {
	return &Server{run: run, spool: spool, log: log, sessions: map[application.Emitter]*session{}}
}

// Bind relie le service au collecteur, et à ce qui rend le fichier d'état du run à reprendre (le collecteur lui-même,
// qui le demande à l'opérateur ; nil : aucun). Il s'appelle avant Serve.
func (s *Server) Bind(intake Intake, states StateFiles) { s.intake, s.states = intake, states }

// Listen ouvre la socket Unix du pod. Une socket laissée par un sidecar précédent est remplacée.
func Listen(path string) (*net.UnixListener, error) {
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, &ListenFailed{Cause: err}
	}
	listener, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
	if err != nil {
		return nil, &ListenFailed{Cause: err}
	}
	return listener, nil
}

// Serve sert les flux de la socket jusqu'à la fin de ctx. Il ne prend qu'une socket Unix : aucun port n'est ouvert.
func (s *Server) Serve(ctx context.Context, listener *net.UnixListener) error {
	server := grpc.NewServer()
	agentv1.RegisterControlPlaneServer(server, s)
	go func() {
		<-ctx.Done()
		server.Stop()
	}()
	return server.Serve(listener)
}

// agents sont les flux de nexus-agent, qui tient awf : l'annulation, la pause et la relance ne vont pas au plugin.
func (s *Server) agents(msg *agentv1.ControlMessage, what string) {
	s.mu.Lock()
	sess := s.sessions[application.EmitterAgent]
	s.mu.Unlock()
	if sess == nil {
		s.log.Warn("aucun flux de nexus-agent n'est ouvert, le message n'est pas remis", "message", what)
		return
	}
	if err := sess.send(msg); err != nil {
		s.log.Warn("le message n'a pas pu être remis à nexus-agent", "message", what, "cause", err)
	}
}

// Cancel relaie à nexus-agent l'annulation du run.
func (s *Server) Cancel() {
	s.agents(&agentv1.ControlMessage{Body: &agentv1.ControlMessage_Cancel{Cancel: &agentv1.Cancel{Reason: "cancelled"}}}, "cancel")
}

// Pause demande à nexus-agent de suspendre awf : le journal est presque plein.
func (s *Server) Pause() {
	s.agents(&agentv1.ControlMessage{Body: &agentv1.ControlMessage_Pause{Pause: &agentv1.Pause{}}}, "pause")
}

// Resume demande à nexus-agent de relancer awf.
func (s *Server) Resume() {
	s.agents(&agentv1.ControlMessage{Body: &agentv1.ControlMessage_Resume{Resume: &agentv1.Resume{}}}, "resume")
}

var _ application.PodAgent = (*Server)(nil)

func originOf(e agentv1.Emitter) (application.Emitter, agentv1.Emitter) {
	if e == agentv1.Emitter_EMITTER_PLUGIN {
		return application.EmitterPlugin, e
	}
	return application.EmitterAgent, agentv1.Emitter_EMITTER_AGENT // un émetteur qui ne se nomme pas est l'agent
}

func (s *Server) Connect(st stream) error {
	first, err := st.Recv()
	if err != nil {
		return err
	}
	hello := first.GetHello()
	if hello == nil {
		return status.Error(codes.InvalidArgument, "Le premier message d'un flux est un Hello.")
	}
	if hello.GetRunId() != s.run {
		return status.Error(codes.PermissionDenied, "Ce collecteur ne reçoit que les messages du run de son pod.")
	}
	origin, wire := originOf(hello.GetEmitter())
	sess := &session{s: st}
	s.mu.Lock()
	s.sessions[origin] = sess
	s.mu.Unlock()
	defer func() { // sauf si une reconnexion a déjà pris la place
		s.mu.Lock()
		if s.sessions[origin] == sess {
			delete(s.sessions, origin)
		}
		s.mu.Unlock()
	}()
	s.intake.Greet(origin, hello.GetResumeAfterSeq())

	for {
		msg, err := st.Recv()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
		if err := s.take(st.Context(), origin, wire, sess, msg); err != nil {
			return err
		}
	}
}

// take traite un message d'un émetteur : il répond à une question, ou remet le message au collecteur puis l'acquitte.
func (s *Server) take(ctx context.Context, origin application.Emitter, wire agentv1.Emitter, sess *session, msg *agentv1.AgentMessage) error {
	relayed := application.Relayed{Origin: origin}
	switch body := msg.GetBody().(type) {
	case *agentv1.AgentMessage_Heartbeat:
		if origin == application.EmitterAgent {
			s.intake.Alive() // le collecteur envoie son propre battement à l'opérateur tant que nexus-agent dit le run vivant
		}
		return nil
	case *agentv1.AgentMessage_DeliveryQuery:
		return s.delivery(ctx, sess)
	case *agentv1.AgentMessage_StateFileQuery:
		return s.restore(ctx, sess)
	case *agentv1.AgentMessage_StateFile:
		relayed.Seq = body.StateFile.GetSeq()
		if body.StateFile.GetPath() == "" { // le contenu voyage par morceaux : il est posé sur le disque, hors du journal
			file := sess.upload.Add(body.StateFile)
			if file == nil {
				return nil
			}
			ref, err := s.keep(origin, file)
			if err != nil {
				s.log.Error("le fichier d'état reçu n'a pas pu être gardé", "cause", err)
				return status.Error(codes.Unavailable, "Le collecteur n'a pas pu garder le fichier d'état. Renvoyez-le.")
			}
			if ref == nil {
				s.log.Warn("fichier d'état refusé : son contenu ne correspond pas à la taille et à l'empreinte annoncées", "emetteur", origin, "seq", file.Seq)
				relayed.Skip = true
			}
			msg = &agentv1.AgentMessage{Body: &agentv1.AgentMessage_StateFile{StateFile: ref}}
		}
		if ref := msg.GetStateFile(); ref != nil { // le journal garde la référence, le contenu se lit à l'envoi
			relayed.State = &application.StateRef{ExecutionID: ref.GetExecutionId(), Path: ref.GetPath(), Size: ref.GetSize(), Sum: ref.GetSha256()}
		}
	case *agentv1.AgentMessage_Lost:
		relayed.Lost = &application.LostRange{First: body.Lost.GetFirstSeq(), Last: body.Lost.GetLastSeq()}
	case *agentv1.AgentMessage_Event, *agentv1.AgentMessage_Result, *agentv1.AgentMessage_Request, *agentv1.AgentMessage_UsageReport, *agentv1.AgentMessage_PluginAbsent:
		relayed.Seq = sequence.Of(msg)
	default:
		return status.Error(codes.InvalidArgument, "Le collecteur ne connaît pas ce message.")
	}
	relayed.Result = msg.GetResult() != nil
	msg.Origin = wire
	payload, err := proto.Marshal(msg)
	if err != nil {
		return status.Error(codes.InvalidArgument, "Le collecteur n'a pas pu lire ce message.")
	}
	relayed.Payload = payload

	receipt, err := s.intake.Receive(relayed)
	if err != nil {
		s.log.Error("un message du pod n'a pas pu être écrit au journal", "emetteur", origin, "seq", relayed.Seq, "cause", err)
		var full *application.JournalFull
		if errors.As(err, &full) {
			return status.Error(codes.ResourceExhausted, "Le journal du collecteur est plein : l'opérateur n'a pas acquitté les messages déjà écrits. Renvoyez le message plus tard.")
		}
		return status.Error(codes.Unavailable, "Le collecteur n'a pas pu écrire le message dans son journal. Renvoyez-le.")
	}
	if relayed.Seq == 0 && relayed.Lost == nil {
		return nil // un message sans numéro ne s'acquitte pas
	}
	if receipt.Verdict == application.Gap {
		if sess.asked && sess.askedAfter == receipt.Last && time.Since(sess.askedAt) < askAgainAfter {
			return nil
		}
		sess.asked, sess.askedAfter, sess.askedAt = true, receipt.Last, time.Now()
		s.log.Info("message en avance sur sa séquence, renvoi demandé à son émetteur", "emetteur", origin, "seq", relayed.Seq, "apres", receipt.Last)
		return sess.send(&agentv1.ControlMessage{Body: &agentv1.ControlMessage_Resend{Resend: &agentv1.Resend{AfterSeq: receipt.Last}}})
	}
	sess.asked = false
	return sess.send(&agentv1.ControlMessage{Body: &agentv1.ControlMessage_Ack{Ack: &agentv1.Ack{Seq: receipt.Last}}})
}

// delivery répond à nexus-agent où en est la livraison. Quand des messages attendent encore l'opérateur, la réponse le
// dit, puis une seconde confirme la livraison dès que l'opérateur a tout acquitté, tant que le flux est ouvert.
func (s *Server) delivery(ctx context.Context, sess *session) error {
	answer := func(complete bool) error {
		return sess.send(&agentv1.ControlMessage{Body: &agentv1.ControlMessage_Delivered{Delivered: &agentv1.Delivered{Complete: complete}}})
	}
	complete := s.intake.Delivered()
	if err := answer(complete); err != nil || complete {
		return err
	}
	go func() {
		// ponytail: la file est relue toutes les 100 ms ; un signal de la file quand elle se vide si ce délai compte.
		tick := time.NewTicker(deliveryPoll)
		defer tick.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-tick.C:
				if s.intake.Delivered() {
					if err := answer(true); err != nil {
						s.log.Warn("la confirmation de livraison n'a pas pu être remise à nexus-agent", "cause", err)
					}
					return
				}
			}
		}
	}()
	return nil
}

// keep pose sur le disque un fichier d'état reçu par morceaux et rend sa référence, nil quand le fichier est invalide.
func (s *Server) keep(origin application.Emitter, file *statefile.File) (*agentv1.StateFile, error) {
	if !file.Valid {
		return nil, nil
	}
	if err := os.MkdirAll(s.spool, 0o700); err != nil {
		return nil, err
	}
	path := filepath.Join(s.spool, fmt.Sprintf("%s-%d", origin, file.Seq))
	if err := os.WriteFile(path, file.Content, 0o600); err != nil {
		return nil, err
	}
	return &agentv1.StateFile{Seq: file.Seq, ExecutionId: file.ExecutionID, Size: uint64(len(file.Content)), Sha256: file.Sum, Path: path}, nil
}

// restore rend à l'émetteur, par morceaux, le fichier d'état du run à reprendre.
func (s *Server) restore(ctx context.Context, sess *session) error {
	if s.states == nil {
		return status.Error(codes.NotFound, "Le collecteur ne détient aucun fichier d'état pour ce run.")
	}
	content, err := s.states.Fetch(ctx)
	if err != nil {
		var none *application.StateMissing
		if errors.As(err, &none) {
			return status.Error(codes.NotFound, "Le collecteur ne détient aucun fichier d'état pour ce run.")
		}
		s.log.Error("le fichier d'état du run à reprendre n'a pas pu être lu", "cause", err)
		return status.Error(codes.Unavailable, "Le collecteur n'a pas pu lire le fichier d'état. Redemandez-le.")
	}
	return statefile.Chunks(content, func(chunk *agentv1.StateFile) error {
		return sess.send(&agentv1.ControlMessage{Body: &agentv1.ControlMessage_StateFile{StateFile: chunk}})
	})
}
