package domain

import "time"

// GateEventType is the type of a gate event (design D6).
type GateEventType string

const (
	VerificationRequested GateEventType = "verification_requested"
	VerificationRefused   GateEventType = "verification_refused"
	VerificationPassed    GateEventType = "verification_passed"
	VerificationFailed    GateEventType = "verification_failed"
	MainMoved             GateEventType = "main_moved"
	BranchMoved           GateEventType = "branch_moved"
	ForgeRefused          GateEventType = "forge_refused"
	MainAdvanced          GateEventType = "main_advanced"
)

// GateEvent is one step of the gate of a change, appended to the stream gate:<project>/<change>.
type GateEvent struct {
	Stream                                                         string
	Version                                                        int
	Type                                                           GateEventType
	At                                                             time.Time
	Run, Branch, Commit, Base, Image, Author, Outcome, Code, Cause string
	Status                                                         int
	Paths                                                          []string
}

// GateStream gives the stream of the gate events of change in project.
func GateStream(project, change string) string {
	return "gate:" + project + "/" + change
}
