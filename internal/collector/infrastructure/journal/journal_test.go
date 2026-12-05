package journal

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"

	agentv1 "github.com/gplanchat/susan/internal/agentproto/nexus/agent/v1"
)

func event(step string) *agentv1.AgentMessage {
	return &agentv1.AgentMessage{Body: &agentv1.AgentMessage_Event{Event: &agentv1.Event{Step: step}}}
}

func request(id string) *agentv1.AgentMessage {
	return &agentv1.AgentMessage{Body: &agentv1.AgentMessage_Request{Request: &agentv1.Request{QuestionId: id}}}
}

func open(t *testing.T, dir string) *Journal {
	t.Helper()
	j, err := Open(dir)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { _ = j.Close() })
	return j
}

func appendAll(t *testing.T, j *Journal, msgs ...*agentv1.AgentMessage) {
	t.Helper()
	for _, m := range msgs {
		if _, err := j.Append(m); err != nil {
			t.Fatalf("Append: %v", err)
		}
	}
}

func seqs(t *testing.T, j *Journal, after uint64, limit int) []uint64 {
	t.Helper()
	records, err := j.Read(after, limit)
	if err != nil {
		t.Fatalf("Read: %v", err)
	}
	out := []uint64{}
	for _, r := range records {
		out = append(out, r.Seq)
	}
	return out
}

func equal(a, b []uint64) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func segments(t *testing.T, dir string) []string {
	t.Helper()
	names, err := filepath.Glob(filepath.Join(dir, "*.seg"))
	if err != nil {
		t.Fatal(err)
	}
	return names
}

func TestAppendNumbersTheMessagesFromOneAndReadsThemBack(t *testing.T) {
	j := open(t, t.TempDir())
	for want := uint64(1); want <= 3; want++ {
		seq, err := j.Append(event("build"))
		if err != nil || seq != want {
			t.Fatalf("Append = %d, %v ; attendu %d", seq, err, want)
		}
	}
	records, err := j.Read(0, 10)
	if err != nil || len(records) != 3 {
		t.Fatalf("Read = %d enregistrements, %v", len(records), err)
	}
	if !proto.Equal(records[0].Message, event("build")) {
		t.Errorf("message relu = %v", records[0].Message)
	}
}

func TestReadStartsAfterANumberAndStopsAtTheLimit(t *testing.T) {
	j := open(t, t.TempDir())
	appendAll(t, j, event("a"), event("b"), event("c"), event("d"))
	if got := seqs(t, j, 1, 2); !equal(got, []uint64{2, 3}) {
		t.Errorf("Read(1, 2) = %v", got)
	}
	if got := seqs(t, j, 4, 10); len(got) != 0 {
		t.Errorf("Read(4, 10) = %v", got)
	}
}

// Scénario « Redémarrage du sidecar » : le journal rouvert garde ses enregistrements et poursuit la numérotation.
func TestAReopenedJournalKeepsItsRecordsAndItsNumbering(t *testing.T) {
	dir := t.TempDir()
	j := open(t, dir)
	appendAll(t, j, event("a"), request("q1"), event("c"))
	if err := j.Close(); err != nil {
		t.Fatal(err)
	}

	again := open(t, dir)
	if again.Last() != 3 {
		t.Fatalf("Last = %d", again.Last())
	}
	if seq, err := again.Append(event("d")); err != nil || seq != 4 {
		t.Fatalf("Append = %d, %v", seq, err)
	}
	if got := seqs(t, again, 2, 10); !equal(got, []uint64{3, 4}) {
		t.Errorf("Read(2) = %v", got)
	}
}

// Scénario « Messages acquittés » : un segment dont tous les messages sont acquittés est supprimé.
func TestAckRemovesASegmentOnceAllItsMessagesAreAcknowledged(t *testing.T) {
	dir := t.TempDir()
	j := open(t, dir)
	big := strings.Repeat("x", 1<<20) // trois messages d'un mégaoctet par segment de 4 Mo
	appendAll(t, j, event(big), event(big), event(big), event(big), event(big))
	if n := len(segments(t, dir)); n != 2 {
		t.Fatalf("%d segments, attendu 2", n)
	}

	if size := j.Size(); size < 5<<20 || size > 5<<20+1024 {
		t.Fatalf("Size = %d octets pour cinq messages d'un mégaoctet", size)
	}
	if err := j.Ack(2); err != nil {
		t.Fatal(err)
	}
	if n := len(segments(t, dir)); n != 2 {
		t.Fatalf("un segment partiellement acquitté a été supprimé : %d segments", n)
	}
	if err := j.Ack(3); err != nil {
		t.Fatal(err)
	}
	if n := len(segments(t, dir)); n != 1 || j.First() != 4 {
		t.Fatalf("%d segments, First = %d", n, j.First())
	}
	if size := j.Size(); size < 2<<20 || size > 2<<20+1024 {
		t.Fatalf("Size = %d octets après la suppression du premier segment", size)
	}
	if got := seqs(t, j, 0, 10); !equal(got, []uint64{4, 5}) {
		t.Errorf("Read(0) = %v", got)
	}

	// Tout est acquitté : le segment d'écriture reste, il porte la numérotation.
	if err := j.Ack(5); err != nil {
		t.Fatal(err)
	}
	if err := j.Close(); err != nil {
		t.Fatal(err)
	}
	if again := open(t, dir); again.Last() != 5 {
		t.Errorf("Last après réouverture = %d", again.Last())
	}
}

// Scénario « Enregistrement tronqué » : le journal s'arrête au premier enregistrement invalide et garde ceux qui précèdent.
func TestOpenStopsAtATruncatedRecordAndKeepsTheValidOnes(t *testing.T) {
	for name, damage := range map[string]func(data []byte) []byte{
		"tronqué":      func(data []byte) []byte { return data[:len(data)-3] },
		"CRC invalide": func(data []byte) []byte { data[len(data)-1] ^= 0xff; return data },
		"zéros":        func(data []byte) []byte { return append(data[:len(data)-11], make([]byte, 64)...) },
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			j := open(t, dir)
			appendAll(t, j, event("a"), event("b"), event("c"))
			if err := j.Close(); err != nil {
				t.Fatal(err)
			}
			path := segments(t, dir)[0]
			data, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path, damage(data), 0o600); err != nil {
				t.Fatal(err)
			}

			again := open(t, dir)
			cut, truncated := again.Truncated()
			if !truncated || cut.Dropped == 0 || again.Last() != 2 {
				t.Fatalf("Truncated = %+v, %v ; Last = %d", cut, truncated, again.Last())
			}
			if seq, err := again.Append(event("d")); err != nil || seq != 3 {
				t.Fatalf("Append = %d, %v", seq, err)
			}
			if got := seqs(t, again, 0, 10); !equal(got, []uint64{1, 2, 3}) {
				t.Errorf("Read(0) = %v", got)
			}
		})
	}
}

func TestAnIntactJournalReportsNoTruncation(t *testing.T) {
	dir := t.TempDir()
	j := open(t, dir)
	appendAll(t, j, event("a"))
	if err := j.Close(); err != nil {
		t.Fatal(err)
	}
	if _, truncated := open(t, dir).Truncated(); truncated {
		t.Error("troncature signalée sur un journal intact")
	}
}

// Une demande est synchronisée avant le retour d'Append ; les événements partagent une synchronisation différée.
func TestARequestIsSyncedAtOnceAndEventsAreSyncedTogether(t *testing.T) {
	j := open(t, t.TempDir())
	var syncs atomic.Int32
	j.fsync = func(*os.File) error { syncs.Add(1); return nil }

	appendAll(t, j, request("q1"))
	if syncs.Load() != 1 {
		t.Fatalf("%d synchronisations après une demande, attendu 1", syncs.Load())
	}
	appendAll(t, j, event("a"), event("b"), event("c"))
	if syncs.Load() != 1 {
		t.Fatalf("%d synchronisations juste après trois événements, attendu 1", syncs.Load())
	}
	time.Sleep(syncEvery + 150*time.Millisecond)
	if syncs.Load() != 2 {
		t.Fatalf("%d synchronisations après le délai, attendu 2", syncs.Load())
	}
}

func TestAFailedSyncRefusesTheRecord(t *testing.T) {
	j := open(t, t.TempDir())
	appendAll(t, j, event("a"))
	j.fsync = func(*os.File) error { return os.ErrInvalid }

	var failed *WriteFailed
	if _, err := j.Append(request("q1")); !errors.As(err, &failed) || !errors.Is(err, os.ErrInvalid) {
		t.Fatalf("Append = %v", err)
	}
	if j.Last() != 1 {
		t.Errorf("Last = %d : l'enregistrement refusé a pris un numéro", j.Last())
	}
}

func TestAppendRefusesAnEmptyOrOversizedMessage(t *testing.T) {
	j := open(t, t.TempDir())
	var empty *EmptyRecord
	if _, err := j.Append(&agentv1.AgentMessage{}); !errors.As(err, &empty) {
		t.Errorf("message vide : %v", err)
	}
	var large *RecordTooLarge
	if _, err := j.Append(event(strings.Repeat("x", segmentSize))); !errors.As(err, &large) || large.Size <= segmentSize {
		t.Errorf("message trop gros : %v", err)
	}
	if j.Last() != 0 {
		t.Errorf("Last = %d", j.Last())
	}
}

// Le journal rouvert sait jusqu'où l'opérateur a acquitté, même à l'intérieur d'un segment qu'il garde.
func TestAReopenedJournalRemembersTheLastAcknowledgedNumber(t *testing.T) {
	dir := t.TempDir()
	j := open(t, dir)
	appendAll(t, j, event("a"), event("b"), event("c"))
	if j.Acked() != 0 {
		t.Fatalf("Acked = %d sur un journal neuf", j.Acked())
	}
	for _, seq := range []uint64{2, 1, 9} { // un acquittement plus ancien ne recule pas, un numéro inconnu s'arrête au dernier
		if err := j.Ack(seq); err != nil {
			t.Fatal(err)
		}
	}
	if j.Acked() != 3 || j.First() != 1 {
		t.Fatalf("Acked = %d, First = %d", j.Acked(), j.First())
	}
	if err := j.Close(); err != nil {
		t.Fatal(err)
	}
	if again := open(t, dir); again.Acked() != 3 {
		t.Fatalf("Acked après réouverture = %d", again.Acked())
	}
}

// Un fichier d'acquittement illisible ou en avance sur le journal est ignoré : les messages repartent comme des rejeux.
func TestAnUnusableAcknowledgementFileIsIgnored(t *testing.T) {
	for name, raw := range map[string][]byte{"tronqué": {0, 1}, "en avance": {0, 0, 0, 0, 0, 0, 0, 9}} {
		dir := t.TempDir()
		j := open(t, dir)
		appendAll(t, j, event("a"))
		if err := j.Close(); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, ackedName), raw, 0o600); err != nil {
			t.Fatal(err)
		}
		if again := open(t, dir); again.Acked() != 0 || again.Last() != 1 {
			t.Errorf("%s : Acked = %d, Last = %d", name, again.Acked(), again.Last())
		}
	}
}
