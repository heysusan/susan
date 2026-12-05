package domain

// LocalStack is the stack that .awf/factory.json of a local folder describes, sent to the operator for a dry run.
type LocalStack struct {
	Compose   []string          `json:"compose"`
	Files     map[string]string `json:"files"`
	Profiles  []string          `json:"profiles,omitempty"`
	AllowRoot []string          `json:"allow_root,omitempty"`
	Image     string            `json:"image,omitempty"`
}

// LocalStackProblem names what is wrong with the local stack.
type LocalStackProblem string

const (
	NoFactoryFile     LocalStackProblem = "no-factory-file"
	Unreadable        LocalStackProblem = "unreadable"
	InvalidJSON       LocalStackProblem = "invalid-json"
	NoRuntime         LocalStackProblem = "no-runtime"
	ImageWithoutFiles LocalStackProblem = "image-without-files"
	MissingFile       LocalStackProblem = "missing-file"
	UnsafeName        LocalStackProblem = "unsafe-name"
)

// LocalStackError is a local stack that cannot be read. Dir is set only when the folder itself cannot be opened.
type LocalStackError struct {
	Problem LocalStackProblem
	File    string
	Dir     string
	Err     error
}

func (*LocalStackError) Error() string   { return "The local stack cannot be read." }
func (e *LocalStackError) Unwrap() error { return e.Err }

// StackCheck is the request of a dry run: the stack of a project, converted and checked by the operator without a run.
type StackCheck struct {
	Project string     `json:"project"`
	Stack   LocalStack `json:"stack"`
}

// StackReport is the answer of a dry run. Warnings is never null in the answer of the operator.
type StackReport struct {
	Verdict  string         `json:"verdict"`
	Warnings []StackWarning `json:"warnings"`
}

// StackWarning is one finding of a dry run.
type StackWarning struct {
	Severity string `json:"severity"`
	Service  string `json:"service,omitempty"`
	Feature  string `json:"feature"`
	Reason   string `json:"reason"`
	Detail   string `json:"detail,omitempty"`
}
