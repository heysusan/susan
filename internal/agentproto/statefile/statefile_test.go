package statefile_test

import (
	"bytes"
	"errors"
	"testing"

	agentv1 "github.com/gplanchat/susan/internal/agentproto/nexus/agent/v1"
	"github.com/gplanchat/susan/internal/agentproto/statefile"
)

func chunks(t *testing.T, content []byte) []*agentv1.StateFile {
	t.Helper()
	var out []*agentv1.StateFile
	if err := statefile.Chunks(content, func(c *agentv1.StateFile) error { out = append(out, c); return nil }); err != nil {
		t.Fatal(err)
	}
	return out
}

func TestAFileCutInChunksComesBackWhole(t *testing.T) {
	for _, size := range []int{0, 10, statefile.ChunkSize, 2*statefile.ChunkSize + 7} {
		content := bytes.Repeat([]byte("s"), size)
		var a statefile.Assembler
		var file *statefile.File
		sent := chunks(t, content)
		for i, c := range sent {
			c.Seq, c.ExecutionId = 4, "exec-1"
			if file = a.Add(c); (file != nil) != (i == len(sent)-1) {
				t.Fatalf("%d bytes: chunk %d of %d returned %v", size, i+1, len(sent), file)
			}
		}
		if !file.Valid || !bytes.Equal(file.Content, content) || file.Seq != 4 || file.ExecutionID != "exec-1" {
			t.Errorf("%d bytes: file %+v", size, file)
		}
	}
}

func TestAFileIsInvalidWhenAChunkIsMissingOrItsDigestIsWrong(t *testing.T) {
	sent := chunks(t, bytes.Repeat([]byte("s"), 2*statefile.ChunkSize+7))
	var a statefile.Assembler
	a.Add(sent[0])
	if file := a.Add(sent[2]); file == nil || file.Valid {
		t.Errorf("a file with a missing chunk: %+v", file)
	}
	one := chunks(t, []byte("hello"))[0]
	one.Sha256 = make([]byte, 32)
	if file := a.Add(one); file == nil || file.Valid {
		t.Errorf("a file with a wrong digest: %+v", file)
	}
	// The assembler starts again after a broken file.
	if file := a.Add(chunks(t, []byte("hello"))[0]); file == nil || !file.Valid {
		t.Errorf("a valid file after a broken one: %+v", file)
	}
}

func TestChunksStopsAtTheFirstError(t *testing.T) {
	refused, calls := errors.New("closed"), 0
	err := statefile.Chunks(bytes.Repeat([]byte("s"), 3*statefile.ChunkSize), func(*agentv1.StateFile) error { calls++; return refused })
	if !errors.Is(err, refused) || calls != 1 {
		t.Errorf("err %v after %d calls", err, calls)
	}
}
