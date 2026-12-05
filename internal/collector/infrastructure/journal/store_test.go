package journal

import (
	"errors"
	"reflect"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"

	agentv1 "github.com/gplanchat/susan/internal/agentproto/nexus/agent/v1"
	"github.com/gplanchat/susan/internal/collector/application"
)

var _ application.Journal = Store{}

// Une perte que le collecteur déclare lui-même se relit comme une perte.
func TestTheStoreReadsBackALossDeclaredByTheCollector(t *testing.T) {
	store := Store{open(t, t.TempDir())}
	written := application.Outbound{Lost: &application.LostRange{First: 3, Last: 9}}
	if entry, err := store.Append(written); err != nil || entry.Seq != 1 || entry.Size == 0 {
		t.Fatalf("Append = %+v, %v", entry, err)
	}
	read, err := store.Read(0, 10)
	if err != nil || len(read) != 1 || !reflect.DeepEqual(read[0].Message, written) {
		t.Fatalf("Read = %+v, %v", read, err)
	}
}

func TestTheStoreRefusesAMessageTheJournalDoesNotKeep(t *testing.T) {
	store := Store{open(t, t.TempDir())}
	now := time.Now()
	var empty *EmptyRecord
	if _, err := store.Append(application.Outbound{Heartbeat: &now}); !errors.As(err, &empty) {
		t.Fatalf("Append d'un battement = %v", err)
	}
}

// Un message relayé d'un émetteur du pod se relit tel qu'il a été reçu, avec son émetteur d'origine.
func TestTheStoreKeepsARelayedMessageAsItCame(t *testing.T) {
	store := Store{open(t, t.TempDir())}
	msg := request("q1")
	msg.GetRequest().Seq = 1
	msg.Origin = agentv1.Emitter_EMITTER_PLUGIN
	payload, err := proto.Marshal(msg)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.Append(application.Outbound{Relayed: &application.Relayed{Origin: application.EmitterPlugin, Seq: 4, Payload: payload}}); err != nil {
		t.Fatal(err)
	}

	read, err := store.Read(0, 10)
	if err != nil || len(read) != 1 || read[0].Message.Relayed == nil {
		t.Fatalf("Read = %+v, %v", read, err)
	}
	relayed, back := read[0].Message.Relayed, &agentv1.AgentMessage{}
	if err := proto.Unmarshal(relayed.Payload, back); err != nil {
		t.Fatal(err)
	}
	if relayed.Origin != application.EmitterPlugin || relayed.Seq != 1 || !proto.Equal(back, msg) { // le numéro relu est celui de l'émetteur
		t.Errorf("message relu : origine %q, %v", relayed.Origin, back)
	}
}

func TestTheStoreRefusesARelayedMessageItCannotDecode(t *testing.T) {
	store := Store{open(t, t.TempDir())}
	var failed *WriteFailed
	if _, err := store.Append(application.Outbound{Relayed: &application.Relayed{Payload: []byte{0xff, 0xff}}}); !errors.As(err, &failed) {
		t.Fatalf("Append = %v", err)
	}
}

// Une référence de fichier d'état se relit comme une référence : chemin, taille et empreinte, sans contenu.
func TestTheStoreReadsBackTheReferenceOfAStateFile(t *testing.T) {
	store := Store{open(t, t.TempDir())}
	ref := &agentv1.AgentMessage{Origin: agentv1.Emitter_EMITTER_AGENT, Body: &agentv1.AgentMessage_StateFile{StateFile: &agentv1.StateFile{
		Seq: 3, ExecutionId: "exec-1", Path: "/states/run.json", Size: 1200, Sha256: []byte{1, 2, 3},
	}}}
	payload, err := proto.Marshal(ref)
	if err != nil {
		t.Fatal(err)
	}
	entry, err := store.Append(application.Outbound{Relayed: &application.Relayed{Origin: application.EmitterAgent, Payload: payload}})
	if err != nil || entry.Size > 100 {
		t.Fatalf("Append = %+v, %v : le journal grossit de la taille d'une référence", entry, err)
	}
	read, err := store.Read(0, 10)
	if err != nil || len(read) != 1 || read[0].Message.Relayed == nil || read[0].Message.Relayed.State == nil {
		t.Fatalf("Read = %+v, %v", read, err)
	}
	want := application.StateRef{ExecutionID: "exec-1", Path: "/states/run.json", Size: 1200, Sum: []byte{1, 2, 3}}
	if got := *read[0].Message.Relayed.State; !reflect.DeepEqual(got, want) {
		t.Errorf("référence relue : %+v", got)
	}
}

// Le résultat du run se relit marqué comme tel : après un redémarrage, le collecteur sait encore que l'opérateur ferme le
// flux derrière lui.
func TestTheStoreReadsBackTheResultOfTheRunAsSuch(t *testing.T) {
	store := Store{open(t, t.TempDir())}
	for _, msg := range []*agentv1.AgentMessage{
		{Origin: agentv1.Emitter_EMITTER_AGENT, Body: &agentv1.AgentMessage_Event{Event: &agentv1.Event{Seq: 1, Step: "build"}}},
		{Origin: agentv1.Emitter_EMITTER_AGENT, Body: &agentv1.AgentMessage_Result{Result: &agentv1.Result{Seq: 2}}},
	} {
		payload, err := proto.Marshal(msg)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := store.Append(application.Outbound{Relayed: &application.Relayed{Origin: application.EmitterAgent, Payload: payload}}); err != nil {
			t.Fatal(err)
		}
	}
	read, err := store.Read(0, 10)
	if err != nil || len(read) != 2 || read[0].Message.Relayed.Result || !read[1].Message.Relayed.Result {
		t.Fatalf("Read = %+v, %v : seul le second message est le résultat", read, err)
	}
}

// Spec run-outbox, « Journal déjà entièrement acquitté » avec le vrai journal : rouvert, il sait que tout est livré,
// alors que son segment d'écriture garde encore les messages.
func TestACollectorOpenedOnADeliveredJournalHasNothingToSend(t *testing.T) {
	dir := t.TempDir()
	j := open(t, dir)
	appendAll(t, j, event("a"), event("b"))
	if err := j.Ack(2); err != nil {
		t.Fatal(err)
	}
	if err := j.Close(); err != nil {
		t.Fatal(err)
	}
	if !application.New(application.Config{RunID: "run-1"}, nil, Store{open(t, dir)}).Delivered() {
		t.Fatal("le journal rouvert a encore des messages à envoyer")
	}

	pending := t.TempDir()
	k := open(t, pending)
	appendAll(t, k, event("a"), event("b"))
	if err := k.Ack(1); err != nil {
		t.Fatal(err)
	}
	if err := k.Close(); err != nil {
		t.Fatal(err)
	}
	if application.New(application.Config{RunID: "run-1"}, nil, Store{open(t, pending)}).Delivered() {
		t.Fatal("un message non acquitté est tenu pour livré")
	}
}
