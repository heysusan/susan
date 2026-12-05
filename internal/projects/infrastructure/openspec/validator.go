// Package openspec holds the driven adapters of the ChangeValidator port: both run `openspec validate <change> --strict`.
// Validator runs it in a working copy on disk (Solo); ForgeValidator runs it on the files of the change read from the
// repository of the item on the forge, at the head of a branch.
package openspec

import (
	"bytes"
	"context"
	"errors"
	"os/exec"
	"regexp"
	"time"

	"github.com/gplanchat/susan/internal/projects/application"
)

// Validator runs the openspec command in Dir, the root of the repository that holds openspec/changes, on the branch checked
// out there. It validates every change there, whatever the repository of the item.
type Validator struct {
	Binary  string        // "openspec" by default
	Dir     string        // repository of the project
	Timeout time.Duration // 30 s by default
}

var _ application.ChangeValidator = (*Validator)(nil)

// name is the shape of a change folder. A name that does not match is never passed to the command: it would be read as an option.
var name = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]*$`)

// Valid returns true when the change passes `openspec validate --strict` in Dir, false when it does not pass or does not exist
// (the command exits with 1), and an error when the command could not run or ended any other way. The repository is not read:
// Dir is the only repository this validator knows.
func (v *Validator) Valid(ctx context.Context, _, change string) (bool, error) {
	if !name.MatchString(change) {
		return false, nil
	}
	ctx, cancel := context.WithTimeout(ctx, timeoutOf(v.Timeout))
	defer cancel()
	return run(ctx, v.Binary, v.Dir, change)
}

func timeoutOf(d time.Duration) time.Duration {
	if d <= 0 {
		return 30 * time.Second
	}
	return d
}

// run runs `openspec validate <change> --strict` in dir. change matches name.
func run(ctx context.Context, binary, dir, change string) (bool, error) {
	if binary == "" {
		binary = "openspec"
	}
	cmd := exec.CommandContext(ctx, binary, "validate", change, "--strict") // #nosec G204 -- the name matches a strict pattern
	cmd.Dir = dir
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	err := cmd.Run()
	if err == nil {
		return true, nil
	}
	var exit *exec.ExitError
	if errors.As(err, &exit) && exit.ExitCode() == 1 {
		return false, nil
	}
	return false, &RunError{Err: err}
}

// RunError means the validation command could not run or ended abnormally (binary missing, timeout, signal). The cause is chained.
type RunError struct{ Err error }

func (*RunError) Error() string   { return "The change validation could not run: see the cause." }
func (e *RunError) Unwrap() error { return e.Err }
