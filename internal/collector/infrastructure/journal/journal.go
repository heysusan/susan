// Package journal écrit sur disque les messages d'un run que l'opérateur n'a pas encore acquittés. Le journal numérote
// les messages à partir de 1, sans trou : c'est la séquence du collecteur. Un segment porte le nom de son premier numéro ;
// un enregistrement y tient en une longueur (4 octets), un CRC32C (4 octets) et le message protobuf.
package journal

import (
	"encoding/binary"
	"fmt"
	"hash/crc32"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"time"

	"google.golang.org/protobuf/proto"

	agentv1 "github.com/gplanchat/susan/internal/agentproto/nexus/agent/v1"
)

const (
	segmentSize = 4 << 20
	headerSize  = 8
	syncEvery   = 200 * time.Millisecond
	suffix      = ".seg"
	ackedName   = "acked" // fichier du dernier numéro acquitté, huit octets
)

var castagnoli = crc32.MakeTable(crc32.Castagnoli)

// Record est un message relu du journal, avec son numéro dans la séquence du collecteur et sa taille sur le disque.
type Record struct {
	Seq     uint64
	Size    int
	Message *agentv1.AgentMessage
}

// Truncation décrit ce qu'Open a écarté après le premier enregistrement invalide : le segment, la position de la coupe
// et le nombre d'octets abandonnés, segments suivants compris.
type Truncation struct {
	Segment string
	Offset  int64
	Dropped int64
}

type Journal struct {
	mu        sync.Mutex
	dir       string
	firsts    []uint64 // premier numéro de chaque segment, croissant ; le dernier est le segment d'écriture
	active    *os.File
	size      int64 // taille valide du segment d'écriture
	last      uint64
	acked     uint64 // dernier numéro acquitté par l'opérateur, gardé dans le fichier ackedName
	dirty     bool
	timer     *time.Timer
	deferred  error // échec d'une synchronisation groupée, rendu à l'écriture suivante
	truncated *Truncation
	fsync     func(*os.File) error
}

// Open ouvre le journal de dir, le crée s'il est absent, et s'arrête au premier enregistrement dont la longueur ou le
// CRC ne correspond pas : ce qui suit est coupé, et Truncated le rapporte.
func Open(dir string) (*Journal, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, &OpenFailed{Cause: err}
	}
	names, err := filepath.Glob(filepath.Join(dir, "*"+suffix))
	if err != nil {
		return nil, &OpenFailed{Cause: err}
	}
	j := &Journal{dir: dir, fsync: (*os.File).Sync}
	for _, name := range names {
		var first uint64
		if _, err := fmt.Sscanf(filepath.Base(name), "%d"+suffix, &first); err == nil {
			j.firsts = append(j.firsts, first)
		}
	}
	sort.Slice(j.firsts, func(a, b int) bool { return j.firsts[a] < j.firsts[b] })
	if len(j.firsts) == 0 {
		if err := j.create(1); err != nil {
			return nil, &OpenFailed{Cause: err}
		}
		return j, nil
	}
	if err := j.recover(); err != nil {
		return nil, &OpenFailed{Cause: err}
	}
	// Le fichier n'est pas synchronisé : absent, tronqué ou en avance sur le journal, il est ignoré, et les messages
	// déjà acquittés que le journal contient encore repartent comme des rejeux.
	if raw, err := os.ReadFile(filepath.Join(dir, ackedName)); err == nil && len(raw) == 8 { // #nosec G304 -- fichier du dossier du journal
		if acked := binary.BigEndian.Uint64(raw); acked <= j.last {
			j.acked = acked
		}
	}
	return j, nil
}

// recover parcourt les segments, coupe après le premier enregistrement invalide et rouvre le dernier segment gardé.
func (j *Journal) recover() error {
	for i, first := range j.firsts {
		data, err := os.ReadFile(j.path(first)) // #nosec G304 -- segment du dossier du journal
		if err != nil {
			return err
		}
		count, valid := scan(data, nil)
		j.last, j.size = first+count-1, valid
		contiguous := i == len(j.firsts)-1 || j.firsts[i+1] == first+count
		if valid == int64(len(data)) && contiguous {
			continue
		}
		cut := &Truncation{Segment: j.path(first), Offset: valid, Dropped: int64(len(data)) - valid}
		for _, later := range j.firsts[i+1:] {
			if info, err := os.Stat(j.path(later)); err == nil {
				cut.Dropped += info.Size()
			}
			if err := os.Remove(j.path(later)); err != nil {
				return err
			}
		}
		if err := os.Truncate(j.path(first), valid); err != nil {
			return err
		}
		j.firsts, j.truncated = j.firsts[:i+1], cut
		break
	}
	file, err := os.OpenFile(j.path(j.firsts[len(j.firsts)-1]), os.O_WRONLY|os.O_APPEND, 0o600) // #nosec G304 -- segment du dossier du journal
	if err != nil {
		return err
	}
	j.active = file
	return nil
}

// scan lit les enregistrements valides de data, appelle each pour chacun, et rend leur nombre et la taille qu'ils
// occupent. Une longueur nulle est invalide : un segment prolongé par des zéros ne produit aucun enregistrement.
func scan(data []byte, each func(index uint64, payload []byte) bool) (count uint64, valid int64) {
	for {
		rest := data[valid:]
		if len(rest) < headerSize {
			return count, valid
		}
		length := int(binary.BigEndian.Uint32(rest))
		if length == 0 || length > len(rest)-headerSize {
			return count, valid
		}
		payload := rest[headerSize : headerSize+length]
		if crc32.Checksum(payload, castagnoli) != binary.BigEndian.Uint32(rest[4:]) {
			return count, valid
		}
		if each != nil && !each(count, payload) {
			return count, valid
		}
		count++
		valid += int64(headerSize + length)
	}
}

func (j *Journal) path(first uint64) string {
	return filepath.Join(j.dir, fmt.Sprintf("%020d%s", first, suffix))
}

// create ouvre un nouveau segment d'écriture et synchronise le dossier, pour que le fichier survive à un arrêt brutal.
func (j *Journal) create(first uint64) error {
	file, err := os.OpenFile(j.path(first), os.O_WRONLY|os.O_APPEND|os.O_CREATE|os.O_EXCL, 0o600) // #nosec G304 -- segment du dossier du journal
	if err != nil {
		return err
	}
	dir, err := os.Open(j.dir) // #nosec G304 -- dossier du journal, fourni par la configuration
	if err == nil {
		err = dir.Sync()
		_ = dir.Close()
	}
	if err != nil {
		_ = file.Close()
		return err
	}
	j.firsts, j.active, j.size = append(j.firsts, first), file, 0
	return nil
}

// Truncated rapporte la coupe faite par Open, quand le journal se terminait par un enregistrement invalide.
func (j *Journal) Truncated() (Truncation, bool) {
	if j.truncated == nil {
		return Truncation{}, false
	}
	return *j.truncated, true
}

// Acked rend le dernier numéro que l'opérateur a acquitté, tel que le journal l'a retenu.
func (j *Journal) Acked() uint64 {
	j.mu.Lock()
	defer j.mu.Unlock()
	return j.acked
}

// First rend le premier numéro que le journal contient encore.
func (j *Journal) First() uint64 {
	j.mu.Lock()
	defer j.mu.Unlock()
	return j.firsts[0]
}

// Last rend le numéro du dernier message écrit, 0 pour un journal neuf.
func (j *Journal) Last() uint64 {
	j.mu.Lock()
	defer j.mu.Unlock()
	return j.last
}

// immediate dit si le message est synchronisé avant le retour d'Append : une demande, le résultat du run et la référence
// du fichier d'état. Les autres partagent une synchronisation, au plus toutes les 200 ms.
func immediate(msg *agentv1.AgentMessage) bool {
	switch msg.GetBody().(type) {
	case *agentv1.AgentMessage_Request, *agentv1.AgentMessage_Result, *agentv1.AgentMessage_StateFile:
		return true
	}
	return false
}

// Append écrit le message à la fin du journal et rend son numéro. Quand il échoue, le message n'a pas de numéro et le
// journal ne le contient pas.
func (j *Journal) Append(msg *agentv1.AgentMessage) (uint64, error) {
	payload, err := proto.Marshal(msg)
	if err != nil {
		return 0, &WriteFailed{Cause: err}
	}
	if len(payload) == 0 {
		return 0, &EmptyRecord{}
	}
	record := make([]byte, headerSize, headerSize+len(payload))
	if len(payload)+headerSize > segmentSize {
		return 0, &RecordTooLarge{Size: len(payload) + headerSize}
	}
	binary.BigEndian.PutUint32(record, uint32(len(payload))) // #nosec G115 -- borné par segmentSize
	binary.BigEndian.PutUint32(record[4:], crc32.Checksum(payload, castagnoli))
	record = append(record, payload...)

	j.mu.Lock()
	defer j.mu.Unlock()
	if j.deferred != nil {
		err, j.deferred = j.deferred, nil
		return 0, &WriteFailed{Cause: err}
	}
	if j.size > 0 && j.size+int64(len(record)) > segmentSize {
		if err := j.rotate(); err != nil {
			return 0, &WriteFailed{Cause: err}
		}
	}
	if _, err := j.active.Write(record); err != nil {
		_ = j.active.Truncate(j.size) // le prochain enregistrement suit le dernier valide
		return 0, &WriteFailed{Cause: err}
	}
	if immediate(msg) {
		if err := j.fsync(j.active); err != nil {
			_ = j.active.Truncate(j.size)
			return 0, &WriteFailed{Cause: err}
		}
		j.dirty = false
	} else if j.dirty = true; j.timer == nil {
		j.timer = time.AfterFunc(syncEvery, j.flush)
	}
	j.size += int64(len(record))
	j.last++
	return j.last, nil
}

// rotate ferme le segment d'écriture, synchronisé, et en ouvre un au numéro suivant.
func (j *Journal) rotate() error {
	if err := j.fsync(j.active); err != nil {
		return err
	}
	j.dirty = false
	if err := j.active.Close(); err != nil {
		return err
	}
	return j.create(j.last + 1)
}

// flush est la synchronisation groupée.
func (j *Journal) flush() {
	j.mu.Lock()
	defer j.mu.Unlock()
	j.timer = nil
	if j.dirty && j.active != nil {
		j.deferred = j.fsync(j.active)
		j.dirty = false
	}
}

// Read rend, dans l'ordre, au plus limit messages de numéro supérieur à after.
func (j *Journal) Read(after uint64, limit int) ([]Record, error) {
	j.mu.Lock()
	defer j.mu.Unlock()
	var out []Record
	for i, first := range j.firsts {
		if len(out) >= limit {
			break
		}
		writing := i == len(j.firsts)-1
		if !writing && j.firsts[i+1] <= after+1 {
			continue // segment entièrement avant after
		}
		data, err := os.ReadFile(j.path(first)) // #nosec G304 -- segment du dossier du journal
		if err != nil {
			return nil, &ReadFailed{Cause: err}
		}
		if writing && int64(len(data)) > j.size {
			data = data[:j.size]
		}
		var decoding error
		scan(data, func(index uint64, payload []byte) bool {
			if first+index <= after {
				return true
			}
			msg := &agentv1.AgentMessage{}
			if decoding = proto.Unmarshal(payload, msg); decoding != nil {
				return false
			}
			out = append(out, Record{Seq: first + index, Size: headerSize + len(payload), Message: msg})
			return len(out) < limit
		})
		if decoding != nil {
			return nil, &ReadFailed{Cause: decoding}
		}
	}
	return out, nil
}

// Ack retient que l'opérateur a acquitté les messages jusqu'à seq, et supprime les segments dont tous les messages ont
// un numéro inférieur ou égal. Le segment d'écriture reste : il porte la numérotation.
func (j *Journal) Ack(seq uint64) error {
	j.mu.Lock()
	defer j.mu.Unlock()
	if seq > j.last {
		seq = j.last
	}
	if seq > j.acked {
		j.acked = seq
		// ponytail: un fichier récrit à chaque acquittement, sans synchronisation ; le perdre ne coûte que des rejeux.
		raw := binary.BigEndian.AppendUint64(nil, seq)
		tmp := filepath.Join(j.dir, ackedName+".tmp")
		if err := os.WriteFile(tmp, raw, 0o600); err != nil {
			return &WriteFailed{Cause: err}
		}
		if err := os.Rename(tmp, filepath.Join(j.dir, ackedName)); err != nil {
			return &WriteFailed{Cause: err}
		}
	}
	for len(j.firsts) > 1 && j.firsts[1] <= seq+1 {
		if err := os.Remove(j.path(j.firsts[0])); err != nil {
			return &WriteFailed{Cause: err}
		}
		j.firsts = j.firsts[1:]
	}
	return nil
}

// Close synchronise ce qui ne l'est pas encore et ferme le segment d'écriture. Un second appel ne fait rien.
func (j *Journal) Close() error {
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.active == nil {
		return nil
	}
	if j.timer != nil {
		j.timer.Stop()
		j.timer = nil
	}
	err := j.deferred
	if j.dirty && err == nil {
		err = j.fsync(j.active)
	}
	if closing := j.active.Close(); err == nil {
		err = closing
	}
	j.active, j.deferred, j.dirty = nil, nil, false
	if err != nil {
		return &WriteFailed{Cause: err}
	}
	return nil
}

// Size rend la place que les segments occupent sur le disque, en octets.
func (j *Journal) Size() int64 {
	j.mu.Lock()
	defer j.mu.Unlock()
	total := j.size
	for _, first := range j.firsts[:len(j.firsts)-1] {
		if info, err := os.Stat(j.path(first)); err == nil {
			total += info.Size()
		}
	}
	return total
}
