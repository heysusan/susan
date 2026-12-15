package domain

// Messages are stable; the context lives in typed fields.

type UnknownItemTypeError struct{ Value string }

func (*UnknownItemTypeError) Error() string {
	return "The item type is unknown: use Epic, Task, Sub-task, Bug or Spike."
}

type UnknownPriorityError struct{ Value string }

func (*UnknownPriorityError) Error() string {
	return "The priority is unknown: use P0, P1, P2 or P3."
}

// InvalidItemError names the first field that an item lacks or gets wrong (id, title, creator, or project when one is
// assigned).
type InvalidItemError struct{ Field string }

func (*InvalidItemError) Error() string {
	return "An item needs an id, a title and a creator, human or agent, with a name."
}

// SelfLinkError means an item names itself as its parent or as one of its blockers. Field is "parent" or "blocked_by".
type SelfLinkError struct {
	ItemID ItemID
	Field  string
}

func (*SelfLinkError) Error() string {
	return "An item cannot be its own parent or its own blocker."
}

// InvalidChangeError means the change of the item does not pass the validation.
type InvalidChangeError struct{ Change string }

func (*InvalidChangeError) Error() string {
	return "The change does not pass the validation: fix it, then confirm the item again."
}

// MissingChangeError means the item names no change, so there is nothing to validate.
type MissingChangeError struct{ ItemID ItemID }

func (*MissingChangeError) Error() string {
	return "The item has no change: link a change to it before you confirm it."
}

// NotInBacklogError means the item left the backlog already. Status is where it stands.
type NotInBacklogError struct{ Status Status }

func (*NotInBacklogError) Error() string {
	return "Only an item in the backlog can be confirmed."
}

// HumanOnlyError means a confirmation came from someone other than a person. Kind is who tried.
type HumanOnlyError struct{ Kind CreatorKind }

func (*HumanOnlyError) Error() string {
	return "Only a person can confirm an item."
}

// UnknownRequestKindError means a request names a kind other than decision, validation or failure-triage.
type UnknownRequestKindError struct{ Value string }

func (*UnknownRequestKindError) Error() string {
	return "The request kind is unknown: use decision, validation or failure-triage."
}

// InvalidRequestError names the first field that a request lacks (id, item, run, question_id, question, resume_step,
// deadline, sequence, recommended) or that its answer lacks (answer).
type InvalidRequestError struct{ Field string }

func (*InvalidRequestError) Error() string {
	return "A request needs an id, an item, a run, a question and its id, a resume step and a deadline, and an answer needs a text."
}

// AlreadyAnsweredError means the request got its answer already; the first one stands.
type AlreadyAnsweredError struct{ RequestID RequestID }

func (*AlreadyAnsweredError) Error() string {
	return "The request is already answered: the first answer stands."
}

// AgentTypeForbiddenError means an agent asked for a type other than Bug or Spike. Type is what it asked for.
type AgentTypeForbiddenError struct{ Type ItemType }

func (*AgentTypeForbiddenError) Error() string {
	return "An agent can create a Bug or a Spike only."
}

// AgentCapReachedError means the agents created as many items as the sprint allows. Cap is that limit.
type AgentCapReachedError struct{ Cap int }

func (*AgentCapReachedError) Error() string {
	return "The agents reached the cap of items for this sprint: ask a person to create the item."
}

// ProjectAlreadySetError means the item has a project already; it keeps it. Project is that project.
type ProjectAlreadySetError struct {
	ItemID  ItemID
	Project string
}

func (*ProjectAlreadySetError) Error() string {
	return "The item has a project already: only an item without project gets one."
}

// ItemClosedError means the item is closed already.
type ItemClosedError struct{ ItemID ItemID }

func (*ItemClosedError) Error() string { return "The item is closed already." }

// UntypedChangeNameError means a change name to draft has no type prefix of pack openspec-tdd. Change is that name.
type UntypedChangeNameError struct{ Change string }

func (*UntypedChangeNameError) Error() string {
	return "The change name has no type prefix: start it with a type of the openspec-tdd pack, then a dash."
}

// InvalidReviewRecordError means egm-review.json is not a JSON object with a findings array. Err is the cause.
type InvalidReviewRecordError struct{ Err error }

func (*InvalidReviewRecordError) Error() string {
	return "The EGM review record is not a JSON object with a findings array."
}

func (e *InvalidReviewRecordError) Unwrap() error { return e.Err }

// InvalidWaiverError means a field of a waiver breaks its rules. Field is gate, reason, author or days.
type InvalidWaiverError struct{ Field string }

func (*InvalidWaiverError) Error() string {
	return "The waiver is invalid: use a kebab-case gate, a reason and an author on one line, and 1 to 30 days."
}
