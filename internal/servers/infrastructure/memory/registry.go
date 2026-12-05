// Package memory is the driven adapter that keeps the registered servers in the process: the list is lost when it stops.
package memory

import (
	"context"
	"sync"

	"github.com/gplanchat/susan/internal/servers/application"
	"github.com/gplanchat/susan/internal/servers/domain"
)

type Registry struct {
	mu      sync.Mutex
	servers []domain.Server
}

func NewRegistry() *Registry { return &Registry{} }

func (r *Registry) List(context.Context) ([]domain.Server, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]domain.Server(nil), r.servers...), nil
}

func (r *Registry) Add(_ context.Context, server domain.Server) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if err := application.EnsureAvailable(r.servers, server); err != nil {
		return err
	}
	r.servers = append(r.servers, server)
	return nil
}

func (r *Registry) Remove(_ context.Context, id domain.ServerID) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	rest, err := application.Without(r.servers, id)
	if err != nil {
		return err
	}
	r.servers = rest
	return nil
}
