package application

import (
	"context"
	"sync"
	"time"

	"github.com/gplanchat/susan/internal/servers/domain"
)

// ServerStatus is a registered server and what the last check of it found.
type ServerStatus struct {
	Server    domain.Server
	Probe     Probe
	CheckedAt time.Time
}

// ListServers returns the registered servers, checking all of them at once.
type ListServers struct {
	registry Registry
	prober   Prober
	now      func() time.Time
}

func NewListServers(registry Registry, prober Prober, now func() time.Time) *ListServers {
	return &ListServers{registry: registry, prober: prober, now: now}
}

func (l *ListServers) Execute(ctx context.Context) ([]ServerStatus, error) {
	servers, err := l.registry.List(ctx)
	if err != nil {
		return nil, &RegistryUnavailableError{Cause: err}
	}
	out := make([]ServerStatus, len(servers))
	var wg sync.WaitGroup
	for i, server := range servers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			out[i] = ServerStatus{Server: server, Probe: l.prober.Probe(ctx, server.Address()), CheckedAt: l.now()}
		}()
	}
	wg.Wait()
	return out, nil
}

// RegisterServer adds a server. The server does not have to answer: it may start after being registered.
type RegisterServer struct {
	registry Registry
	newID    NewID
	now      func() time.Time
}

func NewRegisterServer(registry Registry, newID NewID, now func() time.Time) *RegisterServer {
	return &RegisterServer{registry: registry, newID: newID, now: now}
}

// Execute returns *domain.InvalidNameError, *domain.InvalidAddressError, *NameTakenError or *AddressTakenError
// when the registration is refused.
func (r *RegisterServer) Execute(ctx context.Context, rawName, rawAddress string) (domain.Server, error) {
	name, err := domain.NewName(rawName)
	if err != nil {
		return domain.Server{}, err
	}
	address, err := domain.NewAddress(rawAddress)
	if err != nil {
		return domain.Server{}, err
	}
	server := domain.NewServer(r.newID(), name, address, r.now())
	if err := r.registry.Add(ctx, server); err != nil {
		return domain.Server{}, err
	}
	return server, nil
}

// RemoveServer takes a server out of the list. The runs already known from it stay.
type RemoveServer struct{ registry Registry }

func NewRemoveServer(registry Registry) *RemoveServer { return &RemoveServer{registry: registry} }

func (r *RemoveServer) Execute(ctx context.Context, id domain.ServerID) error {
	return r.registry.Remove(ctx, id)
}
