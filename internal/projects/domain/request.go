package domain

import (
	"slices"
	"strings"
	"time"
)

type (
	RequestID    string
	RunID        string
	RequestKind  string
	RequestState string
)

// The three kinds of request. Information that waits for no answer is not a request: it goes through the plugin's report.
const (
	Decision      RequestKind = "decision"
	Validation    RequestKind = "validation"
	FailureTriage RequestKind = "failure-triage"
)

const (
	RequestOpen     RequestState = "open"
	RequestAnswered RequestState = "answered"
)

// Valid tells whether the kind is one of the three.
func (k RequestKind) Valid() bool { return k.known() }

func (k RequestKind) known() bool { return k == Decision || k == Validation || k == FailureTriage }

// Reversible tells whether the recommended option may be applied at the deadline without you: a decision or a triage can
// be redone, a validation (a merge, a release) cannot.
func (k RequestKind) Reversible() bool { return k == Decision || k == FailureTriage }

// RequestSpec is what a request is made of. Options are optional. QuestionID tells two deposits of the same question apart
// (the plugin and nexus-collector may both send it); the application deduplicates on run and QuestionID.
type RequestSpec struct {
	ID          RequestID
	Item        ItemID
	Run         RunID
	QuestionID  string
	Kind        RequestKind
	Question    string
	Options     []string
	ResumeStep  string // step where the run resumes once answered
	Sequence    int    // rank of the question in its run, from 1: the answer reaches the run as input reponse_<Sequence>
	Recommended string // option applied when the deadline passes on a reversible request; empty for none, else one of Options
	Deadline    time.Time
	AskedAt     time.Time // time of the question; zero for a request recorded before the times were kept
}

// Request is a question that a run asks you. The run is suspended until you answer, once.
type Request struct {
	spec       RequestSpec
	state      RequestState
	response   string
	answeredAt time.Time
}

// NewRequest opens a request. It refuses an unknown kind and a missing id, item, run, question id, question, resume step
// or deadline, so that nothing is recorded for a request that cannot be answered or resumed.
func NewRequest(s RequestSpec) (*Request, error) {
	switch {
	case !s.Kind.known():
		return nil, &UnknownRequestKindError{Value: string(s.Kind)}
	case s.ID == "":
		return nil, &InvalidRequestError{Field: "id"}
	case s.Item == "":
		return nil, &InvalidRequestError{Field: "item"}
	case s.Run == "":
		return nil, &InvalidRequestError{Field: "run"}
	case s.QuestionID == "":
		return nil, &InvalidRequestError{Field: "question_id"}
	case strings.TrimSpace(s.Question) == "":
		return nil, &InvalidRequestError{Field: "question"}
	case strings.TrimSpace(s.ResumeStep) == "":
		return nil, &InvalidRequestError{Field: "resume_step"}
	case s.Deadline.IsZero():
		return nil, &InvalidRequestError{Field: "deadline"}
	case s.Sequence < 1:
		return nil, &InvalidRequestError{Field: "sequence"}
	case s.Recommended != "" && !slices.Contains(s.Options, s.Recommended):
		return nil, &InvalidRequestError{Field: "recommended"}
	}
	s.Options = append([]string(nil), s.Options...)
	return &Request{spec: s, state: RequestOpen}, nil
}

// Answer records the response and the time of the answer. Only the first one is kept.
func (r *Request) Answer(response string, at time.Time) error {
	switch {
	case r.state == RequestAnswered:
		return &AlreadyAnsweredError{RequestID: r.spec.ID}
	case strings.TrimSpace(response) == "":
		return &InvalidRequestError{Field: "answer"}
	}
	r.state, r.response, r.answeredAt = RequestAnswered, response, at
	return nil
}

// Due reports whether the deadline is reached while nobody answered.
func (r *Request) Due(now time.Time) bool {
	return r.state == RequestOpen && !now.Before(r.spec.Deadline)
}

func (r *Request) ID() RequestID       { return r.spec.ID }
func (r *Request) Item() ItemID        { return r.spec.Item }
func (r *Request) Run() RunID          { return r.spec.Run }
func (r *Request) QuestionID() string  { return r.spec.QuestionID }
func (r *Request) Kind() RequestKind   { return r.spec.Kind }
func (r *Request) Question() string    { return r.spec.Question }
func (r *Request) ResumeStep() string  { return r.spec.ResumeStep }
func (r *Request) Sequence() int       { return r.spec.Sequence }
func (r *Request) Recommended() string { return r.spec.Recommended }
func (r *Request) Deadline() time.Time { return r.spec.Deadline }
func (r *Request) State() RequestState { return r.state }
func (r *Request) Response() string    { return r.response }

// AskedAt returns the time of the question, zero when it was not recorded.
func (r *Request) AskedAt() time.Time { return r.spec.AskedAt }

// AnsweredAt returns the time of the answer, zero while open or when it was not recorded.
func (r *Request) AnsweredAt() time.Time { return r.answeredAt }

// Options returns a copy of the proposed answers.
func (r *Request) Options() []string { return append([]string(nil), r.spec.Options...) }
