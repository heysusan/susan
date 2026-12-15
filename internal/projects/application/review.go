package application

import (
	"context"
	"errors"

	"github.com/gplanchat/susan/internal/projects/domain"
)

var errNoReviewReader = errors.New("no review record reader is wired")

// ItemReview reads the EGM review record of the change of an item, from the forge at each call. An unreadable record
// gives the *domain.InvalidReviewRecordError of the reader.
func (s *Service) ItemReview(ctx context.Context, id domain.ItemID) (domain.ReviewRecord, error) {
	const op = "read the review of an item"
	item, found, err := s.Items.Find(ctx, id)
	if err != nil {
		return domain.ReviewRecord{}, &StorageError{Op: op, Err: err}
	}
	if !found {
		return domain.ReviewRecord{}, &ItemNotFoundError{ItemID: id}
	}
	if !hasChange(item) {
		return domain.ReviewRecord{}, &ReviewNotFoundError{Item: id}
	}
	if s.Reviews == nil {
		return domain.ReviewRecord{}, &StorageError{Op: op, Err: errNoReviewReader}
	}
	record, found, err := s.Reviews.ReviewRecord(ctx, item.Project(), item.Change())
	if invalid := (*domain.InvalidReviewRecordError)(nil); errors.As(err, &invalid) {
		return domain.ReviewRecord{}, err
	}
	if err != nil {
		return domain.ReviewRecord{}, &StorageError{Op: op, Err: err}
	}
	if !found {
		return domain.ReviewRecord{}, &ReviewNotFoundError{Item: id}
	}
	return record, nil
}
