package domain

import (
	"strings"
	"time"
)

type (
	ItemID string
	// MilestoneID is the identifier of a milestone of the forge, in the repository of the item. NoMilestone is none.
	MilestoneID int64
	ItemType    string
	Priority    string
	CreatorKind string
)

const (
	Epic    ItemType = "Epic"
	Task    ItemType = "Task"
	SubTask ItemType = "Sub-task"
	Bug     ItemType = "Bug"
	Spike   ItemType = "Spike"
)

const (
	P0 Priority = "P0"
	P1 Priority = "P1"
	P2 Priority = "P2"
	P3 Priority = "P3"
)

const (
	Human CreatorKind = "human"
	Agent CreatorKind = "agent"
)

func (t ItemType) known() bool {
	return t == Epic || t == Task || t == SubTask || t == Bug || t == Spike
}

// NoMilestone is the milestone of an item attached to none.
const NoMilestone MilestoneID = 0

func (p Priority) known() bool { return p == P0 || p == P1 || p == P2 || p == P3 }

// ParsePriority reads a priority written as the contract writes it (P0 to P3); ok is false for anything else.
func ParsePriority(s string) (Priority, bool) {
	p := Priority(s)
	return p, p.known()
}

// Creator is who opened the item: a person, or the agent of a run (Name is then the run it works for).
type Creator struct {
	Kind CreatorKind
	Name string
}

// ItemSpec is what an item is made of. Parent, Change, BlockedBy and ExternalRef are optional.
type ItemSpec struct {
	ID          ItemID
	Type        ItemType
	Title       string
	Description string
	Priority    Priority
	Parent      ItemID
	Change      string // name of the folder under openspec/changes; the content of the change stays in the project repository
	BlockedBy   []ItemID
	Creator     Creator
	ExternalRef string    // reference in another tracker, for a mirror added later; nothing reads it
	Project     string    // project whose workflows the runs of the item use
	ClosedAt    time.Time // zero while the item is open
	CloseReason string
	Milestone   MilestoneID // NoMilestone when the item is attached to none
}

// Item is the aggregate of the tracker: a unit of work, related to a change, whose status is computed from the work done.
type Item struct {
	id          ItemID
	typ         ItemType
	title       string
	description string
	priority    Priority
	parent      ItemID
	change      string
	blockedBy   []ItemID
	creator     Creator
	externalRef string
	project     string
	closedAt    time.Time
	closeReason string
	milestone   MilestoneID
}

// NewItem checks the invariants of an item and opens it. It refuses an unknown type or priority, a missing id,
// title or creator, and an item linked to itself.
func NewItem(s ItemSpec) (*Item, error) {
	switch {
	case !s.Type.known():
		return nil, &UnknownItemTypeError{Value: string(s.Type)}
	case !s.Priority.known():
		return nil, &UnknownPriorityError{Value: string(s.Priority)}
	case s.ID == "":
		return nil, &InvalidItemError{Field: "id"}
	case strings.TrimSpace(s.Title) == "":
		return nil, &InvalidItemError{Field: "title"}
	case (s.Creator.Kind != Human && s.Creator.Kind != Agent) || s.Creator.Name == "":
		return nil, &InvalidItemError{Field: "creator"}
	case s.Milestone < 0:
		return nil, &InvalidItemError{Field: "milestone"}
	case s.Parent == s.ID:
		return nil, &SelfLinkError{ItemID: s.ID, Field: "parent"}
	}
	blockers := make([]ItemID, 0, len(s.BlockedBy))
	seen := map[ItemID]bool{}
	for _, b := range s.BlockedBy {
		if b == s.ID {
			return nil, &SelfLinkError{ItemID: s.ID, Field: "blocked_by"}
		}
		if !seen[b] {
			seen[b] = true
			blockers = append(blockers, b)
		}
	}
	return &Item{
		id: s.ID, typ: s.Type, title: s.Title, description: s.Description, priority: s.Priority, parent: s.Parent,
		change: s.Change, blockedBy: blockers, creator: s.Creator, externalRef: s.ExternalRef,
		project: strings.TrimSpace(s.Project), closedAt: s.ClosedAt, closeReason: s.CloseReason, milestone: s.Milestone,
	}, nil
}

func (i *Item) ID() ItemID          { return i.id }
func (i *Item) Type() ItemType      { return i.typ }
func (i *Item) Title() string       { return i.title }
func (i *Item) Description() string { return i.description }
func (i *Item) Priority() Priority  { return i.priority }
func (i *Item) Parent() ItemID      { return i.parent }
func (i *Item) Change() string      { return i.change }
func (i *Item) Creator() Creator    { return i.creator }
func (i *Item) ExternalRef() string { return i.externalRef }

// Project returns the project whose workflows the runs of the item use, or "" when none was given.
func (i *Item) Project() string { return i.project }

// BlockedBy returns a copy of the items this one waits for, once each, in the order given.
func (i *Item) BlockedBy() []ItemID { return append([]ItemID(nil), i.blockedBy...) }

// AssignProject gives project, trimmed, to an item that has none. It refuses an empty project and an item that has one.
func (i *Item) AssignProject(project string) error {
	project = strings.TrimSpace(project)
	switch {
	case project == "":
		return &InvalidItemError{Field: "project"}
	case i.project != "":
		return &ProjectAlreadySetError{ItemID: i.id, Project: i.project}
	}
	i.project = project
	return nil
}

// Milestone returns the milestone the item is attached to, NoMilestone when none.
func (i *Item) Milestone() MilestoneID { return i.milestone }

// AttachMilestone attaches the item to a milestone; NoMilestone detaches it. It refuses a negative identifier. Whether the
// milestone belongs to the repository of the item is checked by the caller, which reads the forge.
func (i *Item) AttachMilestone(m MilestoneID) error {
	if m < 0 {
		return &InvalidItemError{Field: "milestone"}
	}
	i.milestone = m
	return nil
}

// SetPriority changes the priority of the item. It refuses an unknown priority and keeps the previous one.
func (i *Item) SetPriority(p Priority) error {
	if !p.known() {
		return &UnknownPriorityError{Value: string(p)}
	}
	i.priority = p
	return nil
}

// Close marks the item closed at the given time, with an optional reason. A closed item stays closed.
func (i *Item) Close(at time.Time, reason string) error {
	if i.Closed() {
		return &ItemClosedError{ItemID: i.id}
	}
	i.closedAt, i.closeReason = at.UTC(), strings.TrimSpace(reason)
	return nil
}

// ClosedAt returns when the item was closed, or the zero time while it is open.
func (i *Item) ClosedAt() time.Time { return i.closedAt }

func (i *Item) Closed() bool        { return !i.closedAt.IsZero() }
func (i *Item) CloseReason() string { return i.closeReason }

// AdoptProject gives project to an item that has none and reports whether it did.
func (i *Item) AdoptProject(project string) bool { return adopt(&i.project, project) }

// AdoptChange gives change to an item that has none and reports whether it did.
func (i *Item) AdoptChange(change string) bool { return adopt(&i.change, change) }

// adopt sets *field to value when the field is empty and value is not.
func adopt(field *string, value string) bool {
	if *field != "" || value == "" {
		return false
	}
	*field = value
	return true
}
