package journal

import (
	"google.golang.org/protobuf/proto"

	agentv1 "github.com/gplanchat/susan/internal/agentproto/nexus/agent/v1"
	"github.com/gplanchat/susan/internal/agentproto/sequence"
	"github.com/gplanchat/susan/internal/collector/application"
)

// Store est le journal vu par l'application : il traduit ses messages vers le protobuf du journal et retour.
// Un message relayé d'un émetteur du pod est déjà du protobuf : il s'écrit et se relit tel quel. Du collecteur lui-même,
// seule une perte déclarée s'écrit ; un autre message rend EmptyRecord.
type Store struct{ *Journal }

func (s Store) Append(m application.Outbound) (application.Entry, error) {
	msg := encode(m)
	if m.Relayed != nil {
		if err := proto.Unmarshal(m.Relayed.Payload, msg); err != nil {
			return application.Entry{}, &WriteFailed{Cause: err}
		}
	}
	seq, err := s.Journal.Append(msg)
	if err != nil {
		return application.Entry{}, err
	}
	return application.Entry{Seq: seq, Message: m, Size: headerSize + proto.Size(msg)}, nil
}

func (s Store) Read(after uint64, limit int) ([]application.Entry, error) {
	records, err := s.Journal.Read(after, limit)
	if err != nil {
		return nil, err
	}
	out := make([]application.Entry, 0, len(records))
	for _, r := range records {
		message := decode(r.Message)
		if origin, relayed := origins[r.Message.GetOrigin()]; relayed {
			payload, err := proto.Marshal(r.Message)
			if err != nil {
				return nil, &ReadFailed{Cause: err}
			}
			relayed := &application.Relayed{Origin: origin, Seq: sequence.Of(r.Message), Payload: payload}
			if lost := r.Message.GetLost(); lost != nil {
				relayed.Lost = &application.LostRange{First: lost.GetFirstSeq(), Last: lost.GetLastSeq()}
			}
			if ref := r.Message.GetStateFile(); ref != nil && ref.GetPath() != "" {
				relayed.State = &application.StateRef{ExecutionID: ref.GetExecutionId(), Path: ref.GetPath(), Size: ref.GetSize(), Sum: ref.GetSha256()}
			}
			relayed.Result = r.Message.GetResult() != nil
			message = application.Outbound{Relayed: relayed}
		}
		out = append(out, application.Entry{Seq: r.Seq, Message: message, Size: r.Size})
	}
	return out, nil
}

func encode(m application.Outbound) *agentv1.AgentMessage {
	if m.Lost != nil {
		return &agentv1.AgentMessage{Body: &agentv1.AgentMessage_Lost{Lost: &agentv1.Lost{FirstSeq: m.Lost.First, LastSeq: m.Lost.Last}}}
	}
	return &agentv1.AgentMessage{}
}

func decode(msg *agentv1.AgentMessage) application.Outbound {
	if lost := msg.GetLost(); lost != nil {
		return application.Outbound{Lost: &application.LostRange{First: lost.GetFirstSeq(), Last: lost.GetLastSeq()}}
	}
	return application.Outbound{}
}

// origins sont les émetteurs du pod dont le collecteur relaie les messages. Un message du journal qui en porte un se
// relit tel qu'il a été reçu, sans traduction.
var origins = map[agentv1.Emitter]application.Emitter{
	agentv1.Emitter_EMITTER_AGENT:  application.EmitterAgent,
	agentv1.Emitter_EMITTER_PLUGIN: application.EmitterPlugin,
}
