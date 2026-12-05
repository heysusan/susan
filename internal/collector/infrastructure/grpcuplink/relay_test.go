package grpcuplink

import (
	"bytes"
	"crypto/sha256"
	"testing"

	"google.golang.org/protobuf/proto"

	agentv1 "github.com/gplanchat/susan/internal/agentproto/nexus/agent/v1"
	"github.com/gplanchat/susan/internal/agentproto/statefile"
	"github.com/gplanchat/susan/internal/collector/application"
)

func payload(t *testing.T, msg *agentv1.AgentMessage) []byte {
	t.Helper()
	msg.Origin = agentv1.Emitter_EMITTER_PLUGIN
	out, err := proto.Marshal(msg)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// Un message relayé part sous le numéro du collecteur et garde son émetteur d'origine.
func TestARelayedMessageLeavesUnderTheNumberOfTheCollectorWithItsOrigin(t *testing.T) {
	bodies := map[string]*agentv1.AgentMessage{
		"event":         {Body: &agentv1.AgentMessage_Event{Event: &agentv1.Event{Seq: 2, Step: "build"}}},
		"result":        {Body: &agentv1.AgentMessage_Result{Result: &agentv1.Result{Seq: 2, ExitCode: 3}}},
		"request":       {Body: &agentv1.AgentMessage_Request{Request: &agentv1.Request{Seq: 2, QuestionId: "q1"}}},
		"usage report":  {Body: &agentv1.AgentMessage_UsageReport{UsageReport: &agentv1.UsageReport{Seq: 2, Step: "red"}}},
		"state file":    {Body: &agentv1.AgentMessage_StateFile{StateFile: &agentv1.StateFile{Seq: 2, Path: "/state"}}},
		"plugin absent": {Body: &agentv1.AgentMessage_PluginAbsent{PluginAbsent: &agentv1.PluginAbsent{Seq: 2}}},
	}
	for name, body := range bodies {
		sent := toProto(application.Outbound{Relayed: &application.Relayed{Seq: 7, Payload: payload(t, body)}})
		var seq uint64
		switch {
		case sent.GetEvent() != nil:
			seq = sent.GetEvent().GetSeq()
		case sent.GetResult() != nil:
			seq = sent.GetResult().GetSeq()
		case sent.GetRequest() != nil:
			seq = sent.GetRequest().GetSeq()
		case sent.GetUsageReport() != nil:
			seq = sent.GetUsageReport().GetSeq()
		case sent.GetStateFile() != nil:
			seq = sent.GetStateFile().GetSeq()
		case sent.GetPluginAbsent() != nil:
			seq = sent.GetPluginAbsent().GetSeq()
		}
		if seq != 7 || sent.GetOrigin() != agentv1.Emitter_EMITTER_PLUGIN {
			t.Errorf("%s : numéro %d, origine %v", name, seq, sent.GetOrigin())
		}
	}
	if q := toProto(application.Outbound{Relayed: &application.Relayed{Seq: 7, Payload: payload(t, bodies["request"])}}).GetRequest(); q.GetQuestionId() != "q1" {
		t.Errorf("le contenu du message relayé a changé : %v", q)
	}
}

// Scénario « Perte déclarée par un émetteur du pod » : la perte garde la plage de son émetteur et prend un numéro du
// collecteur.
func TestARelayedLossKeepsTheRangeOfItsEmitterAndTakesANumberOfTheCollector(t *testing.T) {
	lost := &agentv1.AgentMessage{Body: &agentv1.AgentMessage_Lost{Lost: &agentv1.Lost{FirstSeq: 2, LastSeq: 9}}}
	sent := toProto(application.Outbound{Relayed: &application.Relayed{Seq: 7, Payload: payload(t, lost)}})
	if l := sent.GetLost(); l.GetFirstSeq() != 2 || l.GetLastSeq() != 9 || l.GetSeq() != 7 || sent.GetOrigin() != agentv1.Emitter_EMITTER_PLUGIN {
		t.Errorf("perte relayée : %v", sent)
	}
}

// Scénario « Run suspendu » : le contenu part par morceaux, sous le numéro de la référence, et se réassemble à l'identique.
func TestAStateFileLeavesInChunksUnderTheNumberOfItsReference(t *testing.T) {
	content := bytes.Repeat([]byte("s"), 2*statefile.ChunkSize+9)
	sum := sha256.Sum256(content)
	msgs := stateMessages(&application.StateUpload{Origin: application.EmitterAgent, Seq: 7, ExecutionID: "exec-1", Size: uint64(len(content)), Sum: sum[:], Content: content, Valid: true})
	if len(msgs) != 3 {
		t.Fatalf("%d morceaux, attendu 3", len(msgs))
	}
	var assembler statefile.Assembler
	var file *statefile.File
	for _, m := range msgs {
		if m.GetOrigin() != agentv1.Emitter_EMITTER_AGENT || m.GetStateFile().GetSeq() != 7 || m.GetStateFile().GetPath() != "" {
			t.Fatalf("morceau : origine %v, numéro %d, chemin %q", m.GetOrigin(), m.GetStateFile().GetSeq(), m.GetStateFile().GetPath())
		}
		file = assembler.Add(m.GetStateFile())
	}
	if file == nil || !file.Valid || !bytes.Equal(file.Content, content) || !bytes.Equal(file.Sum, sum[:]) || file.ExecutionID != "exec-1" {
		t.Fatalf("fichier réassemblé : %+v", file)
	}
}

// Scénario « Fichier modifié avant l'envoi » : l'écart part comme un fichier que le destinataire ne peut pas valider.
func TestAStateFileThatNoLongerMatchesLeavesAsAFileTheRecipientRefuses(t *testing.T) {
	empty := sha256.Sum256(nil)
	for _, size := range []uint64{0, 12} { // même la référence d'un fichier vide ne passe pas pour un fichier vide valide
		msgs := stateMessages(&application.StateUpload{Origin: application.EmitterAgent, Seq: 7, ExecutionID: "exec-1", Size: size, Sum: empty[:]})
		if len(msgs) != 1 || msgs[0].GetStateFile().GetSeq() != 7 || len(msgs[0].GetStateFile().GetChunk()) != 0 {
			t.Fatalf("écart : %v", msgs)
		}
		var assembler statefile.Assembler
		if file := assembler.Add(msgs[0].GetStateFile()); file == nil || file.Valid {
			t.Fatalf("taille %d : le destinataire valide l'écart : %+v", size, file)
		}
	}
}

func TestTheStateFileQueryLeavesAsSuch(t *testing.T) {
	if toProto(application.Outbound{StateQuery: true}).GetStateFileQuery() == nil {
		t.Fatal("la demande du fichier d'état n'est pas traduite")
	}
}
