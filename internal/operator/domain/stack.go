package domain

import "path/filepath"

// MaxStackBytes bounds the files of a stack together, so that a request cannot fill a Secret with them.
const MaxStackBytes = 1 << 20

// Stack is the description of the services a run needs next to its agent, as the project gives it: Compose files and the
// repository the run works on. The operator converts it to an Environment when it accepts the run.
type Stack struct {
	// Compose lists the Compose files in merge order, each a key of Files. Files may also hold others the Compose files
	// read, such as a .env file.
	Compose    []string
	Files      map[string]string
	Profiles   []string
	AllowRoot  []string // services the project lets run as root
	Repository Repository
	// Image, when set, is the image of the agent: one the project derives from nexus-runner with its tools. Empty: the base
	// image of the operator.
	Image string
}

// StackProblem names what is wrong with a Stack.
type StackProblem string

const (
	NoComposeFile  StackProblem = "no-compose-file"
	MissingFile    StackProblem = "missing-file"
	UnsafeFileName StackProblem = "unsafe-file-name"
	StackTooLarge  StackProblem = "too-large"
	NoRepository   StackProblem = "no-repository"
)

// InvalidStackError says a Stack cannot be converted as it is. File names the file at fault when there is one.
type InvalidStackError struct {
	Problem StackProblem
	File    string
}

func (*InvalidStackError) Error() string { return "The stack of the run is not valid." }

// ValidateFiles checks the files of the stack, without its repository.
func (s Stack) ValidateFiles() error {
	if len(s.Compose) == 0 {
		return &InvalidStackError{Problem: NoComposeFile}
	}
	size := 0
	for name, content := range s.Files {
		if !filepath.IsLocal(name) {
			return &InvalidStackError{Problem: UnsafeFileName, File: name}
		}
		size += len(content)
	}
	if size > MaxStackBytes {
		return &InvalidStackError{Problem: StackTooLarge}
	}
	for _, name := range s.Compose {
		if _, ok := s.Files[name]; !ok {
			return &InvalidStackError{Problem: MissingFile, File: name}
		}
	}
	return nil
}

// Validate checks the shape of the stack, before any file is read as Compose: its files, then its repository.
func (s Stack) Validate() error {
	if err := s.ValidateFiles(); err != nil {
		return err
	}
	if s.Repository.URL == "" || s.Repository.Ref == "" {
		return &InvalidStackError{Problem: NoRepository}
	}
	return nil
}
