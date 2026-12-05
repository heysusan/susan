package application

import (
	"context"

	"github.com/gplanchat/susan/internal/servers/domain"
)

// Registry is the driven port holding the registered servers, in registration order.
// Add returns *NameTakenError or *AddressTakenError, and Remove returns *ServerNotFoundError; the rule is enforced
// where the list is stored, so that two simultaneous registrations cannot both succeed.
type Registry interface {
	List(ctx context.Context) ([]domain.Server, error)
	Add(ctx context.Context, server domain.Server) error
	Remove(ctx context.Context, id domain.ServerID) error
}

// Reason says why a server could not be reached, in terms an operator can act on.
type Reason string

const (
	ReasonNone    Reason = ""
	ReasonTimeout Reason = "timeout" // the server did not answer in time
	ReasonRefused Reason = "refused" // connection refused, or the address cannot be resolved
	ReasonNotAWF  Reason = "not_awf" // something answers, but not the awf serve API
	ReasonTLS     Reason = "tls"     // the TLS handshake failed: a certificate is not trusted, or the server asks for another
	// ReasonPlaintext: the address is http while TLS is configured, so nothing was sent.
	ReasonPlaintext Reason = "plaintext"
)

// Probe is what one check of a server found.
type Probe struct {
	Reachable bool
	Reason    Reason
}

// Prober is the driven port that checks whether an address answers like an awf serve. It never returns the
// remote's body or error text: only the Probe.
type Prober interface {
	Probe(ctx context.Context, address domain.Address) Probe
}

// NewID makes the identifier of a server being registered.
type NewID func() domain.ServerID
