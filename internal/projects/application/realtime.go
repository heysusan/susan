package application

import (
	"context"

	"github.com/gplanchat/susan/internal/projects/domain"
)

// publish sends the events to the dashboards. A nil event is skipped (statusEvent returns nil when the status is unknown),
// and a failure is logged: the change itself is recorded and the next read of the view shows it.
func (s *Service) publish(ctx context.Context, events ...Event) {
	if s.Events == nil {
		return
	}
	var sent []Event
	for _, e := range events {
		if e != nil {
			sent = append(sent, e)
		}
	}
	if err := s.Events.Publish(ctx, sent); err != nil {
		s.logger().Error("real-time update not sent", "error", &PublishFailedError{Err: err})
	}
}

// statusEvent is the status of an item as it is now, or nil when it cannot be computed.
func (s *Service) statusEvent(ctx context.Context, id domain.ItemID) Event {
	c, err := s.Status(ctx, id)
	if err != nil {
		return nil
	}
	return ItemStatusChanged{ItemID: id, Status: c.Status, Blocked: c.Blocked, At: s.Now()}
}
