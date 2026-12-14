package application

import (
	"cmp"
	"context"
	"slices"
	"time"

	"github.com/gplanchat/susan/internal/projects/domain"
)

// ConversationEntryKind says whether an entry of a conversation is a question of a run or your answer.
type ConversationEntryKind string

const (
	QuestionEntry ConversationEntryKind = "question"
	AnswerEntry   ConversationEntryKind = "answer"
)

// ConversationEntry is a question of a run or the answer to it. At is zero for a request recorded before the times were
// kept. Options is set on a question only.
type ConversationEntry struct {
	Kind    ConversationEntryKind
	Request domain.RequestID
	Text    string
	At      time.Time
	Options []string
}

// Conversation returns the questions of the resumption chain of a run and their answers, in chronological order.
// The root of a run nobody linked, or of any run when the service has no Links, is the run itself, as for Server.root.
func (s *Service) Conversation(ctx context.Context, run domain.RunID) ([]ConversationEntry, error) {
	root := run
	if s.Links != nil {
		r, found, err := s.Links.Root(ctx, run)
		if err != nil {
			return nil, &StorageError{Op: "read the conversation of a run", Err: err}
		}
		if found {
			root = r
		}
	}
	requests, err := s.Requests.ByRun(ctx, root)
	if err != nil {
		return nil, &StorageError{Op: "read the conversation of a run", Err: err}
	}
	type ranked struct {
		entry    ConversationEntry
		sequence int
	}
	all := make([]ranked, 0, 2*len(requests))
	for _, r := range requests {
		all = append(all, ranked{ConversationEntry{Kind: QuestionEntry, Request: r.ID(), Text: r.Question(), At: r.AskedAt(), Options: r.Options()}, r.Sequence()})
		if r.State() == domain.RequestAnswered {
			all = append(all, ranked{ConversationEntry{Kind: AnswerEntry, Request: r.ID(), Text: r.Response(), At: r.AnsweredAt()}, r.Sequence()})
		}
	}
	// Stable: the answer of a request follows its question when both have the same time and sequence.
	slices.SortStableFunc(all, func(a, b ranked) int {
		return cmp.Or(a.entry.At.Compare(b.entry.At), cmp.Compare(a.sequence, b.sequence))
	})
	entries := make([]ConversationEntry, len(all))
	for i, r := range all {
		entries[i] = r.entry
	}
	return entries, nil
}
