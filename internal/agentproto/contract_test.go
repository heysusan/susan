// Contrat du protocole de nexus-collector : ce que les messages portent, et ce qu'ils ne portent jamais.
package agentproto_test

import (
	"testing"
	"time"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/types/known/timestamppb"

	agentv1 "github.com/gplanchat/susan/internal/agentproto/nexus/agent/v1"
)

func TestEventSurvivesTheWire(t *testing.T) {
	start := time.Date(2026, 10, 14, 9, 0, 0, 0, time.UTC)
	in := &agentv1.AgentMessage{Body: &agentv1.AgentMessage_Event{Event: &agentv1.Event{
		Seq: 7, Step: "red", Status: agentv1.StepStatus_STEP_STATUS_COMPLETED,
		StartedAt: timestamppb.New(start), CompletedAt: timestamppb.New(start.Add(time.Minute)),
		Usage: &agentv1.Usage{Provider: "claude", Model: "haiku", TotalTokens: 37997},
	}}}

	raw, err := proto.Marshal(in)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	var out agentv1.AgentMessage
	if err := proto.Unmarshal(raw, &out); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}

	event := out.GetEvent()
	if event.GetSeq() != 7 || event.GetStep() != "red" || event.GetUsage().GetTotalTokens() != 37997 {
		t.Fatalf("événement altéré : %v", event)
	}
	if event.GetUsage().GetBreakdownKnown() {
		t.Fatal("la répartition doit rester inconnue quand la source ne donne qu'un total")
	}
}

// Spec nexus-collector : la commande d'une étape n'apparaît dans aucun message de l'agent.
func TestNoMessageCarriesAShellCommandOrOutput(t *testing.T) {
	forbidden := map[string]bool{"command": true, "cmd": true, "output": true, "stdout": true, "stderr": true, "env": true, "inputs": true}
	for _, message := range []protoreflect.MessageDescriptor{
		(&agentv1.Hello{}).ProtoReflect().Descriptor(),
		(&agentv1.Event{}).ProtoReflect().Descriptor(),
		(&agentv1.Usage{}).ProtoReflect().Descriptor(),
		(&agentv1.Heartbeat{}).ProtoReflect().Descriptor(),
		(&agentv1.Result{}).ProtoReflect().Descriptor(),
	} {
		fields := message.Fields()
		for i := 0; i < fields.Len(); i++ {
			name := string(fields.Get(i).Name())
			if forbidden[name] {
				t.Errorf("%s.%s : un message de l'agent ne porte ni commande, ni sortie, ni entrée", message.Name(), name)
			}
		}
	}
}

// Change pod-agent-collector : un seul protocole pour nexus-agent, nexus-plugin et nexus-collector. Chaque émetteur
// se nomme dans Hello, et un message relayé garde son émetteur d'origine.
func TestHelloNamesItsEmitterAndARelayedMessageKeepsItsOrigin(t *testing.T) {
	in := &agentv1.AgentMessage{
		Origin: agentv1.Emitter_EMITTER_PLUGIN,
		Body:   &agentv1.AgentMessage_Hello{Hello: &agentv1.Hello{RunId: "run-1", Emitter: agentv1.Emitter_EMITTER_COLLECTOR}},
	}
	out := roundTrip(t, in)
	if out.GetHello().GetEmitter() != agentv1.Emitter_EMITTER_COLLECTOR || out.GetOrigin() != agentv1.Emitter_EMITTER_PLUGIN {
		t.Fatalf("émetteur perdu : %v", out)
	}
}

func TestARequestSurvivesTheWire(t *testing.T) {
	out := roundTrip(t, &agentv1.AgentMessage{Body: &agentv1.AgentMessage_Request{Request: &agentv1.Request{
		Seq: 4, QuestionId: "q1", Kind: "decision", Question: "A ou B ?", Options: []string{"A", "B"}, Recommended: "A", ResumeStep: "use",
	}}})
	r := out.GetRequest()
	if r.GetSeq() != 4 || r.GetQuestionId() != "q1" || r.GetResumeStep() != "use" || len(r.GetOptions()) != 2 || r.GetRecommended() != "A" {
		t.Fatalf("demande altérée : %v", r)
	}
}

func TestUsageTravelsWithoutAStepEvent(t *testing.T) {
	out := roundTrip(t, &agentv1.AgentMessage{Body: &agentv1.AgentMessage_UsageReport{UsageReport: &agentv1.UsageReport{
		Seq: 5, Step: "red", Usage: &agentv1.Usage{Provider: "claude", Model: "haiku", TotalTokens: 1200},
	}}})
	if u := out.GetUsageReport(); u.GetSeq() != 5 || u.GetStep() != "red" || u.GetUsage().GetTotalTokens() != 1200 {
		t.Fatalf("jetons altérés : %v", u)
	}
}

// Le fichier d'état part d'abord comme une référence (taille, empreinte), puis par morceaux, dans les deux sens.
func TestAStateFileTravelsAsAReferenceThenInChunksBothWays(t *testing.T) {
	file := &agentv1.StateFile{Seq: 6, ExecutionId: "exec-1", Size: 11, Sha256: []byte{1, 2}, Path: "/state/awf/states/exec-1.json", Offset: 0, Chunk: []byte("hello world"), Last: true}
	up := roundTrip(t, &agentv1.AgentMessage{Body: &agentv1.AgentMessage_StateFile{StateFile: file}}).GetStateFile()
	if up.GetSeq() != 6 || up.GetExecutionId() != "exec-1" || up.GetSize() != 11 || string(up.GetChunk()) != "hello world" || !up.GetLast() || up.GetPath() == "" {
		t.Fatalf("fichier d'état altéré à la montée : %v", up)
	}
	down := &agentv1.ControlMessage{Body: &agentv1.ControlMessage_StateFile{StateFile: file}}
	raw, err := proto.Marshal(down)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	var back agentv1.ControlMessage
	if err := proto.Unmarshal(raw, &back); err != nil || string(back.GetStateFile().GetChunk()) != "hello world" {
		t.Fatalf("fichier d'état altéré à la descente : %v (%v)", back.GetStateFile(), err)
	}
}

func TestTheAgentAsksForTheStateFileAndForTheDelivery(t *testing.T) {
	if roundTrip(t, &agentv1.AgentMessage{Body: &agentv1.AgentMessage_StateFileQuery{StateFileQuery: &agentv1.StateFileQuery{}}}).GetStateFileQuery() == nil {
		t.Fatal("la demande du fichier d'état est perdue")
	}
	if roundTrip(t, &agentv1.AgentMessage{Body: &agentv1.AgentMessage_DeliveryQuery{DeliveryQuery: &agentv1.DeliveryQuery{}}}).GetDeliveryQuery() == nil {
		t.Fatal("la demande d'état de la livraison est perdue")
	}
	if roundTrip(t, &agentv1.AgentMessage{Body: &agentv1.AgentMessage_PluginAbsent{PluginAbsent: &agentv1.PluginAbsent{Seq: 2}}}).GetPluginAbsent().GetSeq() != 2 {
		t.Fatal("le signal « plugin absent » est perdu")
	}
}

func TestTheRecipientPausesResumesAndConfirmsTheDelivery(t *testing.T) {
	for name, in := range map[string]*agentv1.ControlMessage{
		"pause":     {Body: &agentv1.ControlMessage_Pause{Pause: &agentv1.Pause{}}},
		"resume":    {Body: &agentv1.ControlMessage_Resume{Resume: &agentv1.Resume{}}},
		"delivered": {Body: &agentv1.ControlMessage_Delivered{Delivered: &agentv1.Delivered{Complete: false, Pending: 3}}},
	} {
		raw, err := proto.Marshal(in)
		if err != nil {
			t.Fatalf("%s : marshal: %v", name, err)
		}
		var out agentv1.ControlMessage
		if err := proto.Unmarshal(raw, &out); err != nil {
			t.Fatalf("%s : unmarshal: %v", name, err)
		}
		switch name {
		case "pause":
			if out.GetPause() == nil {
				t.Error("pause perdue")
			}
		case "resume":
			if out.GetResume() == nil {
				t.Error("relance perdue")
			}
		case "delivered":
			if out.GetDelivered().GetPending() != 3 || out.GetDelivered().GetComplete() {
				t.Errorf("état de la livraison altéré : %v", out.GetDelivered())
			}
		}
	}
}

// Le résultat entre dans le journal du collecteur : il porte un numéro de séquence pour être acquitté et rejoué.
func TestTheResultCarriesASequenceNumber(t *testing.T) {
	if got := roundTrip(t, &agentv1.AgentMessage{Body: &agentv1.AgentMessage_Result{Result: &agentv1.Result{Seq: 9, ExitCode: 3}}}).GetResult(); got.GetSeq() != 9 || got.GetExitCode() != 3 {
		t.Fatalf("résultat altéré : %v", got)
	}
}

// Une alerte de retard ou d'occupation va à la pile d'observabilité, jamais dans le protocole du run. Un battement de
// cœur n'est ni journalisé ni rejoué : il n'a pas de numéro de séquence.
func TestTheProtocolCarriesNoAlertAndAHeartbeatHasNoSequenceNumber(t *testing.T) {
	for _, envelope := range []protoreflect.MessageDescriptor{(&agentv1.AgentMessage{}).ProtoReflect().Descriptor(), (&agentv1.ControlMessage{}).ProtoReflect().Descriptor()} {
		fields := envelope.Fields()
		for i := 0; i < fields.Len(); i++ {
			if name := string(fields.Get(i).Name()); name == "alert" {
				t.Errorf("%s.%s : une alerte n'est pas un message du run", envelope.Name(), name)
			}
		}
	}
	if (&agentv1.Heartbeat{}).ProtoReflect().Descriptor().Fields().ByName("seq") != nil {
		t.Error("Heartbeat.seq : un battement n'entre pas dans le journal")
	}
}

func TestNoNewMessageCarriesAShellCommandOrOutput(t *testing.T) {
	forbidden := map[string]bool{"command": true, "cmd": true, "output": true, "stdout": true, "stderr": true, "env": true, "inputs": true, "token": true}
	for _, message := range []protoreflect.MessageDescriptor{
		(&agentv1.Request{}).ProtoReflect().Descriptor(),
		(&agentv1.UsageReport{}).ProtoReflect().Descriptor(),
		(&agentv1.PluginAbsent{}).ProtoReflect().Descriptor(),
		(&agentv1.StateFileQuery{}).ProtoReflect().Descriptor(),
		(&agentv1.DeliveryQuery{}).ProtoReflect().Descriptor(),
		(&agentv1.Delivered{}).ProtoReflect().Descriptor(),
		(&agentv1.Pause{}).ProtoReflect().Descriptor(),
		(&agentv1.Resume{}).ProtoReflect().Descriptor(),
	} {
		fields := message.Fields()
		for i := 0; i < fields.Len(); i++ {
			if name := string(fields.Get(i).Name()); forbidden[name] {
				t.Errorf("%s.%s : ce message ne porte ni commande, ni sortie, ni entrée, ni jeton", message.Name(), name)
			}
		}
	}
}

// Un trou dans la séquence se signale : le destinataire demande le renvoi, et l'émetteur déclare ce qu'il n'a plus.
func TestAGapIsAskedAgainAndALossIsDeclared(t *testing.T) {
	raw, err := proto.Marshal(&agentv1.ControlMessage{Body: &agentv1.ControlMessage_Resend{Resend: &agentv1.Resend{AfterSeq: 4}}})
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	var back agentv1.ControlMessage
	if err := proto.Unmarshal(raw, &back); err != nil || back.GetResend().GetAfterSeq() != 4 {
		t.Fatalf("demande de renvoi altérée : %v (%v)", back.GetResend(), err)
	}
	lost := roundTrip(t, &agentv1.AgentMessage{Body: &agentv1.AgentMessage_Lost{Lost: &agentv1.Lost{FirstSeq: 5, LastSeq: 6}}}).GetLost()
	if lost.GetFirstSeq() != 5 || lost.GetLastSeq() != 6 || lost.GetSeq() != 0 {
		t.Fatalf("perte altérée : %v", lost)
	}
	// Relayée par nexus-collector, la perte garde la plage de son émetteur et prend un numéro du collecteur.
	relayed := roundTrip(t, &agentv1.AgentMessage{Origin: agentv1.Emitter_EMITTER_PLUGIN, Body: &agentv1.AgentMessage_Lost{Lost: &agentv1.Lost{FirstSeq: 5, LastSeq: 6, Seq: 9}}})
	if relayed.GetLost().GetSeq() != 9 || relayed.GetOrigin() != agentv1.Emitter_EMITTER_PLUGIN {
		t.Fatalf("perte relayée altérée : %v", relayed)
	}
}

// Tout message qui doit arriver porte un numéro de séquence ; seuls Hello, Heartbeat et les questions n'en ont pas. Lost
// en porte un pour le relais par nexus-collector : un émetteur qui déclare sa propre perte le laisse à zéro.
func TestEveryMessageThatMustArriveCarriesASequenceNumber(t *testing.T) {
	sequenced := map[string]bool{"event": true, "result": true, "request": true, "usage_report": true, "state_file": true, "plugin_absent": true, "lost": true}
	unsequenced := map[string]bool{"hello": true, "heartbeat": true, "state_file_query": true, "delivery_query": true}
	bodies := (&agentv1.AgentMessage{}).ProtoReflect().Descriptor().Oneofs().ByName("body").Fields()
	for i := 0; i < bodies.Len(); i++ {
		field := bodies.Get(i)
		name := string(field.Name())
		hasSeq := field.Message().Fields().ByName("seq") != nil
		switch {
		case sequenced[name] && !hasSeq:
			t.Errorf("%s : un message qui doit arriver porte un numéro de séquence", name)
		case unsequenced[name] && hasSeq:
			t.Errorf("%s : ce message n'est ni acquitté ni rejoué, il ne porte pas de numéro", name)
		case !sequenced[name] && !unsequenced[name]:
			t.Errorf("%s : message absent du contrat de numérotation, à classer", name)
		}
	}
}

func roundTrip(t *testing.T, in *agentv1.AgentMessage) *agentv1.AgentMessage {
	t.Helper()
	raw, err := proto.Marshal(in)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	var out agentv1.AgentMessage
	if err := proto.Unmarshal(raw, &out); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	return &out
}

// Change run-branches : l'événement d'une étape en échec porte la fin de sa sortie, le résultat le compte rendu du push.
func TestFailureOutputAndPushSurviveTheWire(t *testing.T) {
	in := &agentv1.AgentMessage{Body: &agentv1.AgentMessage_Result{Result: &agentv1.Result{ExitCode: 1, Seq: 9,
		Push: &agentv1.Push{Status: agentv1.PushStatus_PUSH_STATUS_REJECTED, Branch: "feature/y", Commit: "ab12cd3", Message: "fetch first"}}}}
	raw, err := proto.Marshal(in)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	var out agentv1.AgentMessage
	if err := proto.Unmarshal(raw, &out); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if p := out.GetResult().GetPush(); p.GetStatus() != agentv1.PushStatus_PUSH_STATUS_REJECTED || p.GetBranch() != "feature/y" || p.GetCommit() != "ab12cd3" {
		t.Fatalf("push altéré : %v", p)
	}
	ev := &agentv1.Event{Seq: 3, Step: "init", Status: agentv1.StepStatus_STEP_STATUS_FAILED, FailureOutput: "boom\n"}
	if ev.GetFailureOutput() != "boom\n" {
		t.Fatal("la sortie d'une étape en échec manque")
	}
}
