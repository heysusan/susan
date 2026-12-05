package domain

import "time"

// Emitter names who sends the messages of a run on a flow. Sequence numbers belong to an emitter: a message is identified by
// the run, its emitter and its number.
type Emitter string

const (
	EmitterAgent     Emitter = "agent"
	EmitterPlugin    Emitter = "plugin"
	EmitterCollector Emitter = "collector"
)

// Verdict is what a sequence number says of a message, against the last number received from its emitter.
type Verdict int

const (
	// Fresh is the message that follows the last one received: it is applied, then acknowledged.
	Fresh Verdict = iota
	// Replay is a message already received: it is acknowledged and not applied again.
	Replay
	// Gap is a message ahead of its sequence: something between the last one received and this one never came. It is
	// neither applied nor acknowledged; the emitter is asked to send again, and answers with the messages or with a loss.
	Gap
)

func (v Verdict) String() string {
	return [...]string{"fresh", "replay", "gap"}[v]
}

// Judge tells whether a message of an emitter is new, a replay or ahead of its sequence. It changes nothing.
func (r *Run) Judge(e Emitter, seq uint64) Verdict {
	switch last := r.LastSeqOf(e); {
	case seq <= last:
		return Replay
	case seq == last+1:
		return Fresh
	}
	return Gap
}

// TakeSeq takes the sequence number of a message of an emitter. It returns true for the message that follows the last one
// received, and false for a replay, for a message ahead of its sequence, and for a run that is over.
func (r *Run) TakeSeq(e Emitter, seq uint64) bool {
	if !r.state.IsActive() || r.Judge(e, seq) != Fresh {
		return false
	}
	r.setSeq(e, seq)
	return true
}

func (r *Run) setSeq(e Emitter, seq uint64) {
	if e == EmitterAgent {
		r.lastSeq = seq
		return
	}
	if r.seqs == nil {
		r.seqs = map[Emitter]uint64{}
	}
	r.seqs[e] = seq
}

// Loss is a range of messages that an emitter declared it can no longer send.
type Loss struct {
	Emitter     Emitter
	First, Last uint64
}

// MaxLosses bounds the ranges a run keeps. Past it the oldest ranges are forgotten; LostCount stays exact.
const MaxLosses = 32

// DeclareLost records that the emitter lost the messages first to last, and moves its sequence past them. Only the part
// that follows the last message received is lost: a range already received, or declared before, records nothing. A range
// that starts beyond the next expected message is refused, because a gap comes before it. It returns true when something
// was recorded.
func (r *Run) DeclareLost(e Emitter, first, last uint64) bool {
	if !r.state.IsActive() || last < first {
		return false
	}
	next := r.LastSeqOf(e) + 1
	if first > next || last < next {
		return false
	}
	first = next
	r.recordLoss(e, first, last)
	r.setSeq(e, last)
	return true
}

// RecordRelayedLoss records a loss that a collector relays for an emitter of its pod. The range is in the numbers of that
// emitter, which the operator does not follow: the declaration takes its place in the sequence of the collector, and
// the caller judges and takes that number. It returns true when something was recorded.
func (r *Run) RecordRelayedLoss(origin Emitter, first, last uint64) bool {
	if !r.state.IsActive() || last < first {
		return false
	}
	r.recordLoss(origin, first, last)
	return true
}

func (r *Run) recordLoss(e Emitter, first, last uint64) {
	if n := len(r.lost); n > 0 && r.lost[n-1].Emitter == e && r.lost[n-1].Last+1 == first {
		r.lost[n-1].Last = last
	} else {
		r.lost = append(r.lost, Loss{Emitter: e, First: first, Last: last})
		if len(r.lost) > MaxLosses {
			r.lost = r.lost[len(r.lost)-MaxLosses:]
		}
	}
	if r.lostCount == nil {
		r.lostCount = map[Emitter]uint64{}
	}
	r.lostCount[e] += last - first + 1
}

// Losses returns the ranges of lost messages, oldest first, at most MaxLosses of them.
func (r *Run) Losses() []Loss { return append([]Loss(nil), r.lost...) }

// LostCount returns how many messages of the emitter were lost over the whole run.
func (r *Run) LostCount(e Emitter) uint64 { return r.lostCount[e] }

func copyCounts(in map[Emitter]uint64) map[Emitter]uint64 {
	out := make(map[Emitter]uint64, len(in))
	for e, n := range in {
		out[e] = n
	}
	return out
}

// LastSeqOf returns the last number taken for the emitter: an acknowledgement covers its messages up to this number.
func (r *Run) LastSeqOf(e Emitter) uint64 {
	if e == EmitterAgent {
		return r.lastSeq
	}
	return r.seqs[e]
}

// allSeqs returns the last number of every emitter that sent something.
func (r *Run) allSeqs() map[Emitter]uint64 {
	out := make(map[Emitter]uint64, len(r.seqs)+1)
	for e, seq := range r.seqs {
		out[e] = seq
	}
	if r.lastSeq > 0 {
		out[EmitterAgent] = r.lastSeq
	}
	return out
}

// sameChangeWindow is how far apart two emitters may date one step change. The plugin and the agent run on the same clock;
// what separates their times is the moment awf writes its state file.
const sameChangeWindow = time.Second

type transition struct {
	status string
	at     time.Time
}

// Transitions remembers the last change of each step of a run, so that the same change reported by two emitters (the
// plugin and the agent) counts once. The zero value is ready to use. It is not safe for concurrent use.
type Transitions struct {
	last map[string]transition
}

// New reports whether the change is a new one, and remembers it then. The same status on the same step is the same change
// when it is not dated more than sameChangeWindow after the one remembered, or when one of the two has no time. A step that
// runs again (a loop, a retry) changes later than that, and counts again.
func (t *Transitions) New(step, status string, at time.Time) bool {
	if prev, ok := t.last[step]; ok && prev.status == status {
		if at.IsZero() || prev.at.IsZero() || !at.After(prev.at.Add(sameChangeWindow)) {
			return false
		}
	}
	if t.last == nil {
		t.last = map[string]transition{}
	}
	t.last[step] = transition{status: status, at: at}
	return true
}

// JudgeRange judges a message that stands for the numbers first to last: the latest step event of a burst, applied for
// the ones before it. It is new when its range reaches the next expected number, a replay when the emitter already gave
// its last number, and ahead of its sequence when a hole separates it from the last message received.
func (r *Run) JudgeRange(e Emitter, first, last uint64) Verdict {
	switch seen := r.LastSeqOf(e); {
	case last <= seen:
		return Replay
	case first <= seen+1:
		return Fresh
	}
	return Gap
}

// TakeThrough takes the numbers first to last of an emitter at once. It returns false for a replay, for a range ahead of
// its sequence and for a run that is over.
func (r *Run) TakeThrough(e Emitter, first, last uint64) bool {
	if !r.state.IsActive() || r.JudgeRange(e, first, last) != Fresh {
		return false
	}
	r.setSeq(e, last)
	return true
}

// SeeStep takes the step of an event whose sequence number is handled apart. With a time the current step follows
// Observe, so that an event older than what set it does not bring it back; without one the step is set as is.
func (r *Run) SeeStep(step string, at time.Time) error {
	if !r.state.IsActive() {
		return r.refuse("step")
	}
	if at.IsZero() {
		r.currentStep = step
		return nil
	}
	r.Observe(step, at)
	return nil
}
