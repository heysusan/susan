package application

import "github.com/gplanchat/susan/internal/servers/domain"

// Messages are stable; the context lives in typed fields.

type ServerNotFoundError struct{ ID domain.ServerID }

func (*ServerNotFoundError) Error() string { return "No server has this identifier." }

type NameTakenError struct{ Name domain.Name }

func (*NameTakenError) Error() string { return "A server already has this name." }

type AddressTakenError struct{ Address domain.Address }

func (*AddressTakenError) Error() string { return "A server already has this address." }

// RegistryUnavailableError means the list of servers cannot be read or written.
type RegistryUnavailableError struct{ Cause error }

func (*RegistryUnavailableError) Error() string {
	return "The list of servers cannot be read or written."
}
func (e *RegistryUnavailableError) Unwrap() error { return e.Cause }
