package main

import "github.com/gplanchat/susan/internal/susancli/domain"

// ConfigMissingError reports that neither the SUSAN_* variables nor the configuration file give an address and a
// token.
type ConfigMissingError struct{}

func (*ConfigMissingError) Error() string {
	return "No operator address or token is configured: set SUSAN_ENDPOINT and SUSAN_TOKEN, or the endpoint and token keys of susan/config.json."
}

// ConfigFileError reports a configuration file that exists but cannot be read or understood.
type ConfigFileError struct {
	Path string
	Err  error
}

func (*ConfigFileError) Error() string {
	return "The susan configuration file cannot be read: check its permissions and that it holds JSON with an endpoint key."
}
func (e *ConfigFileError) Unwrap() error { return e.Err }

// ConfigInsecureError reports a configuration file that gives the token in use and that the group or other users
// have a right on.
type ConfigInsecureError struct{ Path string }

func (*ConfigInsecureError) Error() string {
	return "The susan configuration file holds the token and other users have a right on it: run chmod 600 on it."
}

// UsageError reports a wrong command line: unknown option, missing argument.
type UsageError struct{ Message string }

func (*UsageError) Error() string { return "The command line is wrong: see susan --help." }

// RunEndedError reports that watch followed a run to a terminal state other than completed. It is not a failure of
// the command: the exit code is 1 and nothing more is printed.
type RunEndedError struct{ State domain.State }

func (*RunEndedError) Error() string { return "The run ended without completing." }

// StackCheckError wraps the error of a stack dry run with the Compose files of the request, so that the failure can
// name them.
type StackCheckError struct {
	Compose []string
	Err     error
}

func (*StackCheckError) Error() string { return "The stack dry run failed." }

func (e *StackCheckError) Unwrap() error { return e.Err }

// StackRefusedError reports a dry run whose verdict is refused. It is not a failure of the command: the report is
// printed already and the exit code is 1.
type StackRefusedError struct{}

func (*StackRefusedError) Error() string { return "The operator refused the stack." }

// SoloDockerMissingError reports that the docker command cannot be found.
type SoloDockerMissingError struct{}

func (*SoloDockerMissingError) Error() string {
	return "The docker command cannot be found: the Solo edition needs Docker Compose."
}

// SoloNotRunningError reports that no dashboard container of the Compose project runs, or that reading its token
// failed. Err holds the docker failure, whose standard error output never goes into the message.
type SoloNotRunningError struct {
	Project string
	Err     error
}

func (*SoloNotRunningError) Error() string {
	return "No dashboard of the Compose project runs: start the Solo edition with docker compose up -d, or name its project with --project."
}
func (e *SoloNotRunningError) Unwrap() error { return e.Err }

// SoloTokenMissingError reports that the keys volume of the Solo edition holds no client token.
type SoloTokenMissingError struct{}

func (*SoloTokenMissingError) Error() string {
	return "The keys volume of the Solo edition holds no client token: run docker compose up -d in its folder."
}
