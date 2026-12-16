package application

import (
	"context"

	"github.com/gplanchat/susan/internal/projects/domain"
)

// GateView is whether the project of an item is gated, and the gate events of its change in append order.
type GateView struct {
	Gated  bool
	Events []domain.GateEvent
}

// Gate reads the gate of item: Gated of its project, and the events of the stream of its change, none without a change.
func (s *Service) Gate(ctx context.Context, id domain.ItemID) (GateView, error) {
	if s.GateEvents == nil {
		return GateView{}, &NotConfiguredError{Port: "GateEvents"}
	}
	item, found, err := s.Items.Find(ctx, id)
	if err != nil {
		return GateView{}, &StorageError{Op: "read the gate of an item", Err: err}
	}
	if !found {
		return GateView{}, &ItemNotFoundError{ItemID: id}
	}
	v := GateView{Gated: s.gated(item.Project()), Events: []domain.GateEvent{}}
	if !hasChange(item) {
		return v, nil
	}
	if v.Events, err = s.GateEvents.Stream(ctx, s.gateStream(item)); err != nil {
		return GateView{}, &StorageError{Op: "read the gate of an item", Err: err}
	}
	return v, nil
}

// gated says whether project is gated; false without Gated.
func (s *Service) gated(project string) bool {
	return s.Gated != nil && s.Gated(project)
}
