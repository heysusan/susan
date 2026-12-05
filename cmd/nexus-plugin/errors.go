package main

// SendError means the plugin could not prepare its flow to the recipient. Op names the step; the cause is chained.
type SendError struct {
	Op  string
	Err error
}

func (*SendError) Error() string {
	return "The plugin could not prepare its flow to the recipient of the run: see the cause."
}
func (e *SendError) Unwrap() error { return e.Err }

// NotAcknowledgedError means the recipient did not acknowledge a request or a usage report in time. The cause is chained.
type NotAcknowledgedError struct{ Err error }

func (*NotAcknowledgedError) Error() string {
	return "The recipient of the run did not acknowledge the message in time: check that nexus-collector runs in the pod, or that nexus-operator answers."
}
func (e *NotAcknowledgedError) Unwrap() error { return e.Err }

// NotConfiguredError means an operation ran while the plugin has no recipient. Variable names the setting to give.
type NotConfiguredError struct{ Variable string }

func (*NotConfiguredError) Error() string {
	return "The plugin has no recipient for the messages of the run: set NEXUS_AGENT_SOCKET to the socket of nexus-collector, or NEXUS_AGENT_ENDPOINT to the address of nexus-operator."
}

// MissingInputError means an operation lacks an input. Operation and Input name them.
type MissingInputError struct{ Operation, Input string }

func (*MissingInputError) Error() string { return "The operation lacks a required input." }

// UnknownOperationError means the workflow called an operation that the plugin does not have.
type UnknownOperationError struct{ Operation string }

func (*UnknownOperationError) Error() string {
	return "The plugin has no such operation: use ask or report."
}
