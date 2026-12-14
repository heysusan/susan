package application_test

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/gplanchat/susan/internal/projects/application"
	"github.com/gplanchat/susan/internal/projects/domain"
)

func conversationOf(t *testing.T, e *env, run domain.RunID) []application.ConversationEntry {
	t.Helper()
	entries, err := e.svc.Conversation(context.Background(), run)
	if err != nil {
		t.Fatalf("conversation of %s: %v", run, err)
	}
	return entries
}

func wantEntries(t *testing.T, got []application.ConversationEntry, want ...application.ConversationEntry) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("entries %+v, want %+v", got, want)
	}
	for i := range want {
		g, w := got[i], want[i]
		if g.Kind != w.Kind || g.Request != w.Request || g.Text != w.Text || !g.At.Equal(w.At) || !slices.Equal(g.Options, w.Options) {
			t.Errorf("entry %d: %+v, want %+v", i, g, w)
		}
	}
}

func TestConversationAcrossAResumption(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	_ = e.store.Links().Link(ctx, "r1", "a", "r1", domain.WorkRun)
	_ = e.store.Links().Link(ctx, "r2", "a", "r1", domain.WorkRun)
	e.svc.Links = e.store.Links()
	c := deposit("a")
	c.Run = "r1"
	q, _, err := e.svc.Deposit(ctx, c)
	if err != nil {
		t.Fatal(err)
	}
	answered := now.Add(3 * time.Minute)
	e.now = answered
	if err := e.svc.Answer(ctx, q.ID(), "sqlite"); err != nil {
		t.Fatal(err)
	}

	want := []application.ConversationEntry{
		{Kind: application.QuestionEntry, Request: "r1/q1", Text: "Quelle base ?", At: now, Options: []string{"sqlite", "postgres"}},
		{Kind: application.AnswerEntry, Request: "r1/q1", Text: "sqlite", At: answered},
	}
	wantEntries(t, conversationOf(t, e, "r1"), want...)
	wantEntries(t, conversationOf(t, e, "r2"), want...)
}

func TestConversationOfARunWithoutQuestion(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	_ = e.store.Links().Link(ctx, "r1", "a", "r1", domain.WorkRun)
	e.svc.Links = e.store.Links()

	entries := conversationOf(t, e, "r1")

	if entries == nil || len(entries) != 0 {
		t.Fatalf("entries %#v, want an empty list", entries)
	}
}

func TestConversationOrdersOldRequestsBySequence(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	_ = e.store.Links().Link(ctx, "r1", "a", "r1", domain.WorkRun)
	e.svc.Links = e.store.Links()
	for i, question := range []string{"Question 1 ?", "Question 2 ?"} {
		q, err := domain.NewRequest(domain.RequestSpec{
			ID: domain.RequestID("r1/q" + string(rune('1'+i))), Item: "a", Run: "r1", QuestionID: "q" + string(rune('1'+i)),
			Kind: domain.Decision, Question: question, ResumeStep: "apply", Sequence: i + 1, Deadline: now.Add(time.Hour),
		})
		if err != nil {
			t.Fatal(err)
		}
		if err := e.store.Requests().Deposit(ctx, q, []byte(`{}`)); err != nil {
			t.Fatal(err)
		}
		if i == 0 {
			if err := q.Answer("Réponse 1", time.Time{}); err != nil {
				t.Fatal(err)
			}
			if err := e.store.Requests().Save(ctx, q); err != nil {
				t.Fatal(err)
			}
		}
	}

	wantEntries(t, conversationOf(t, e, "r1"),
		application.ConversationEntry{Kind: application.QuestionEntry, Request: "r1/q1", Text: "Question 1 ?"},
		application.ConversationEntry{Kind: application.AnswerEntry, Request: "r1/q1", Text: "Réponse 1"},
		application.ConversationEntry{Kind: application.QuestionEntry, Request: "r1/q2", Text: "Question 2 ?"},
	)
}

func TestConversationQuestionCarriesItsOptions(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	_ = e.store.Links().Link(ctx, "r1", "a", "r1", domain.WorkRun)
	e.svc.Links = e.store.Links()
	c := deposit("a")
	c.Run, c.Options = "r1", []string{"A", "B"}
	if _, _, err := e.svc.Deposit(ctx, c); err != nil {
		t.Fatal(err)
	}

	wantEntries(t, conversationOf(t, e, "r1"),
		application.ConversationEntry{Kind: application.QuestionEntry, Request: "r1/q1", Text: "Quelle base ?", At: now, Options: []string{"A", "B"}},
	)
}

// unlinkedRunFiles deposits and answers a request of run r9, which the fake RunItems maps to item-1 and the links do not
// know, and checks its conversation before and after the answer.
func unlinkedRunFiles(t *testing.T, e *env) {
	t.Helper()
	ctx := context.Background()
	e.addItem(t, "item-1", domain.Task)
	e.svc.RunItems = fakeRunItems{"r9": "item-1"}
	c := deposit("")
	c.Run = "r9"
	q, _, err := e.svc.Deposit(ctx, c)
	if err != nil {
		t.Fatal(err)
	}
	question := application.ConversationEntry{Kind: application.QuestionEntry, Request: "r9/q1", Text: "Quelle base ?", At: now, Options: []string{"sqlite", "postgres"}}

	wantEntries(t, conversationOf(t, e, "r9"), question)

	answered := now.Add(5 * time.Minute)
	e.now = answered
	if err := e.svc.Answer(ctx, q.ID(), "postgres"); err != nil {
		t.Fatal(err)
	}

	wantEntries(t, conversationOf(t, e, "r9"), question,
		application.ConversationEntry{Kind: application.AnswerEntry, Request: "r9/q1", Text: "postgres", At: answered},
	)
}

func TestConversationOfAnUnlinkedRun(t *testing.T) {
	e := newEnv(t)
	e.svc.Links = e.store.Links()

	unlinkedRunFiles(t, e)
}

func TestConversationWithoutLinks(t *testing.T) {
	e := newEnv(t)
	e.svc.Links = nil

	unlinkedRunFiles(t, e)
}
