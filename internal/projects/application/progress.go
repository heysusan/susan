package application

import "github.com/gplanchat/susan/internal/projects/domain"

// Place says where a file or a folder of a change is: nowhere, on the drafting branch, or on the main branch.
type Place string

const (
	PlaceNone   Place = "none"
	PlaceBranch Place = "branch"
	PlaceMain   Place = "main"
)

// ProgressReason says why the progress of a change is not known.
type ProgressReason string

const (
	UntrackedProject ProgressReason = "untracked-project"
	ForgeUnavailable ProgressReason = "forge-unavailable"
)

// TaskCount is the checked and total numbered tasks of the tasks.md of a change.
type TaskCount struct{ Done, Total int }

// ChangeProgress is the progress of a change, as the forge holds it. Reason is set when Known is false; Tasks is nil when no
// tasks.md was found; a URL is empty when its branch does not exist. ChangeBranch is the name of the build branch found on
// the forge (domain.ChangeBranches), empty when none exists. Review is nil when the change has no EGM review record.
// ReviewStatus is the status the review record gives, empty when there is no readable record or no status.
type ChangeProgress struct {
	Known             bool
	Reason            ProgressReason
	DraftingBranch    bool
	Accepted          Place
	Archived          Place
	Tasks             *TaskCount
	DraftingBranchURL string
	ChangeBranch      string
	ChangeBranchURL   string
	Review            *domain.ReviewCounts
	ReviewStatus      string
}

// ChangeRef names a change of a project.
type ChangeRef struct{ Project, Change string }
