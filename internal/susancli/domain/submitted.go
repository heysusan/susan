package domain

// Submitted is the answer to a submission: the run as the operator returned it, the item the run is linked to, and
// whether the dashboard created that item for this run.
type Submitted struct {
	Run         Run
	Item        string
	ItemCreated bool
}
