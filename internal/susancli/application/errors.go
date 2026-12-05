package application

// DashboardError is a failure of a call to the dashboard. Code is one of the codes of docs/susan.md; Subject is the
// project or the run the caller asked for. The message is fixed: neither the cause nor an input value is in it.
type DashboardError struct {
	Code    string
	Subject string
	// Change is the change input of a submission, for item_ambiguous.
	Change string
	// Items are the identifiers of the items of the change, for item_ambiguous.
	Items []string
	// Refusal is what the operator said of its refusal, for run_not_started.
	Refusal *Refusal
	Problem string // problem of an InvalidStackError of the operator, empty otherwise
	File    string // file of an InvalidStackError of the operator, empty otherwise
	Err     error
}

// Refusal is the refusal of the operator that the dashboard relays with run_not_started.
type Refusal struct {
	Code, Title, Hint string
}

func (*DashboardError) Error() string   { return "The operator could not complete the request." }
func (e *DashboardError) Unwrap() error { return e.Err }
