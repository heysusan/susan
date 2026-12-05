// Package statefile cuts the state file of a run into the chunks of the run protocol and puts them back together. Both
// recipients of the protocol (nexus-collector and nexus-operator) and its emitters share it.
package statefile

import (
	"bytes"
	"crypto/sha256"

	agentv1 "github.com/gplanchat/susan/internal/agentproto/nexus/agent/v1"
)

const (
	// MaxSize bounds a state file held in memory. AWF writes 280 KB for 500 steps.
	MaxSize = 16 << 20
	// ChunkSize is the size of the chunks Chunks sends.
	ChunkSize = 64 << 10
)

// File is a state file whose last chunk came. Valid tells that every chunk came at its offset and that the content has
// the size and the digest its emitter announced.
type File struct {
	Seq         uint64
	ExecutionID string
	Content     []byte
	Sum         []byte
	Valid       bool
}

// Assembler gathers the chunks of one flow. Its zero value is ready.
type Assembler struct {
	seq       uint64
	execution string
	size      uint64
	sum       []byte
	content   []byte
	broken    bool // a chunk came at the wrong offset, or the file is larger than MaxSize
	open      bool
}

// Add takes a chunk and returns the file at its last chunk, nil before.
func (a *Assembler) Add(c *agentv1.StateFile) *File {
	if !a.open || a.seq != c.GetSeq() || c.GetOffset() == 0 {
		*a = Assembler{seq: c.GetSeq(), execution: c.GetExecutionId(), size: c.GetSize(), sum: c.GetSha256(), open: true}
	}
	if c.GetOffset() != uint64(len(a.content)) || len(a.content)+len(c.GetChunk()) > MaxSize {
		a.broken = true
	}
	if !a.broken {
		a.content = append(a.content, c.GetChunk()...)
	}
	if !c.GetLast() {
		return nil
	}
	sum := sha256.Sum256(a.content)
	file := &File{Seq: a.seq, ExecutionID: a.execution, Content: a.content, Sum: sum[:],
		Valid: !a.broken && uint64(len(a.content)) == a.size && bytes.Equal(sum[:], a.sum)}
	*a = Assembler{}
	return file
}

// Chunks hands content to send in chunks of ChunkSize, each with the size and the digest of the whole file. An empty
// file is one empty last chunk. It stops at the first error of send.
func Chunks(content []byte, send func(*agentv1.StateFile) error) error {
	sum := sha256.Sum256(content)
	for offset := 0; ; offset += ChunkSize {
		end := min(offset+ChunkSize, len(content))
		last := end == len(content)
		if err := send(&agentv1.StateFile{Size: uint64(len(content)), Sha256: sum[:], Offset: uint64(offset), Chunk: content[offset:end], Last: last}); err != nil {
			return err
		}
		if last {
			return nil
		}
	}
}
