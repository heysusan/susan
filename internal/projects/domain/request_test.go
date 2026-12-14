package domain_test

import (
	"errors"
	"testing"
	"time"

	"github.com/gplanchat/susan/internal/projects/domain"
)

var (
	deadline   = time.Date(2026, 11, 2, 9, 0, 0, 0, time.UTC)
	askedAt    = time.Date(2026, 11, 1, 9, 0, 0, 123456789, time.UTC)
	answeredAt = time.Date(2026, 11, 1, 9, 5, 0, 987654321, time.UTC)
)

func requestSpec() domain.RequestSpec {
	return domain.RequestSpec{
		ID: "req-1", Item: "item-1", Run: "run-1", QuestionID: "q1", Kind: domain.Decision,
		Question: "Quelle base utiliser ?", Options: []string{"sqlite", "postgres"}, ResumeStep: "apply", Sequence: 1, Deadline: deadline,
	}
}

func TestARequestIsOpenedWithItsQuestionAndItsResumeStep(t *testing.T) {
	r, err := domain.NewRequest(requestSpec())
	if err != nil {
		t.Fatal(err)
	}

	if r.State() != domain.RequestOpen || r.ResumeStep() != "apply" || r.Run() != "run-1" || r.Item() != "item-1" {
		t.Fatalf("demande : %+v", r)
	}
}

func TestARequestWithoutResumeStepIsRefused(t *testing.T) {
	s := requestSpec()
	s.ResumeStep = " "

	_, err := domain.NewRequest(s)

	var target *domain.InvalidRequestError
	if !errors.As(err, &target) || target.Field != "resume_step" {
		t.Fatalf("erreur : %v", err)
	}
}

func TestARequestMissingAFieldIsRefused(t *testing.T) {
	for field, edit := range map[string]func(*domain.RequestSpec){
		"id":          func(s *domain.RequestSpec) { s.ID = "" },
		"item":        func(s *domain.RequestSpec) { s.Item = "" },
		"run":         func(s *domain.RequestSpec) { s.Run = "" },
		"question_id": func(s *domain.RequestSpec) { s.QuestionID = "" },
		"question":    func(s *domain.RequestSpec) { s.Question = "" },
		"deadline":    func(s *domain.RequestSpec) { s.Deadline = time.Time{} },
		"sequence":    func(s *domain.RequestSpec) { s.Sequence = 0 },
		"recommended": func(s *domain.RequestSpec) { s.Recommended = "mysql" },
	} {
		s := requestSpec()
		edit(&s)

		_, err := domain.NewRequest(s)

		var target *domain.InvalidRequestError
		if !errors.As(err, &target) || target.Field != field {
			t.Errorf("%s : %v", field, err)
		}
	}
}

func TestOnlyThreeKindsOfRequestExist(t *testing.T) {
	for _, k := range []domain.RequestKind{domain.Decision, domain.Validation, domain.FailureTriage} {
		s := requestSpec()
		s.Kind = k
		if _, err := domain.NewRequest(s); err != nil {
			t.Errorf("%s : %v", k, err)
		}
	}
	s := requestSpec()
	s.Kind = "information"

	_, err := domain.NewRequest(s)

	var target *domain.UnknownRequestKindError
	if !errors.As(err, &target) || target.Value != "information" {
		t.Fatalf("erreur : %v", err)
	}
}

func TestTheFirstAnswerIsKeptAndTheSecondIsRefused(t *testing.T) {
	r, _ := domain.NewRequest(requestSpec())
	if err := r.Answer("sqlite", answeredAt); err != nil {
		t.Fatal(err)
	}

	err := r.Answer("postgres", answeredAt)

	var target *domain.AlreadyAnsweredError
	if !errors.As(err, &target) || target.RequestID != "req-1" {
		t.Fatalf("erreur : %v", err)
	}
	if r.State() != domain.RequestAnswered || r.Response() != "sqlite" {
		t.Fatalf("réponse : %q, état %s", r.Response(), r.State())
	}
}

func TestAnEmptyAnswerIsRefusedAndTheRequestStaysOpen(t *testing.T) {
	r, _ := domain.NewRequest(requestSpec())

	err := r.Answer("  ", answeredAt)

	var target *domain.InvalidRequestError
	if !errors.As(err, &target) || target.Field != "answer" || r.State() != domain.RequestOpen {
		t.Fatalf("erreur : %v, état %s", err, r.State())
	}
}

func TestARequestIsDueOnceItsDeadlineIsReachedWhileOpen(t *testing.T) {
	r, _ := domain.NewRequest(requestSpec())

	if r.Due(deadline.Add(-time.Second)) || !r.Due(deadline) {
		t.Fatal("échéance mal calculée")
	}
	_ = r.Answer("sqlite", answeredAt)
	if r.Due(deadline.Add(time.Hour)) {
		t.Fatal("une demande répondue n'échoit pas")
	}
}

func TestTheOptionsAreCopied(t *testing.T) {
	s := requestSpec()
	r, _ := domain.NewRequest(s)

	s.Options[0] = "changé"
	r.Options()[1] = "changé"

	if got := r.Options(); got[0] != "sqlite" || got[1] != "postgres" {
		t.Fatalf("options : %v", got)
	}
}

func TestOnlyADecisionOrATriageHasARecommendedOptionApplied(t *testing.T) {
	for kind, want := range map[domain.RequestKind]bool{domain.Decision: true, domain.FailureTriage: true, domain.Validation: false} {
		if kind.Reversible() != want {
			t.Errorf("%s : %v", kind, !want)
		}
	}
}

func TestRequestKeepsItsAskedAndAnsweredTimes(t *testing.T) {
	t.Run("an open request has the time of its question and no time of answer", func(t *testing.T) {
		s := requestSpec()
		s.AskedAt = askedAt
		r, _ := domain.NewRequest(s)

		if !r.AskedAt().Equal(askedAt) || !r.AnsweredAt().IsZero() {
			t.Fatalf("asked at %v, answered at %v", r.AskedAt(), r.AnsweredAt())
		}
	})
	t.Run("the answer records its time", func(t *testing.T) {
		s := requestSpec()
		s.AskedAt = askedAt
		r, _ := domain.NewRequest(s)
		if err := r.Answer("sqlite", answeredAt); err != nil {
			t.Fatal(err)
		}

		if !r.AnsweredAt().Equal(answeredAt) || !r.AskedAt().Equal(askedAt) {
			t.Fatalf("asked at %v, answered at %v", r.AskedAt(), r.AnsweredAt())
		}
	})
	t.Run("a refused second answer keeps the time of the first", func(t *testing.T) {
		r, _ := domain.NewRequest(requestSpec())
		_ = r.Answer("sqlite", answeredAt)
		_ = r.Answer("postgres", answeredAt.Add(time.Hour))

		if !r.AnsweredAt().Equal(answeredAt) {
			t.Fatalf("answered at %v", r.AnsweredAt())
		}
	})
	t.Run("a request recorded without a time has zero times", func(t *testing.T) {
		r, _ := domain.NewRequest(requestSpec())
		_ = r.Answer("sqlite", time.Time{})

		if !r.AskedAt().IsZero() || !r.AnsweredAt().IsZero() {
			t.Fatalf("asked at %v, answered at %v", r.AskedAt(), r.AnsweredAt())
		}
	})
}
