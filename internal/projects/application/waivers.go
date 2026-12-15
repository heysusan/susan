package application

import (
	"context"
	"errors"
	"maps"
	"slices"
	"strings"

	"github.com/gplanchat/susan/internal/projects/domain"
)

var errNoWaiverRepository = errors.New("no waiver repository is wired")

// waiverItem reads the item of a waiver.
func (s *Service) waiverItem(ctx context.Context, op string, id domain.ItemID) (*domain.Item, error) {
	if s.Waivers == nil {
		return nil, &StorageError{Op: op, Err: errNoWaiverRepository}
	}
	item, found, err := s.Items.Find(ctx, id)
	if err != nil {
		return nil, &StorageError{Op: op, Err: err}
	}
	if !found {
		return nil, &ItemNotFoundError{ItemID: id}
	}
	return item, nil
}

// GrantWaiver records a waiver of gate for the change of an item, granted today for days days. A field that breaks the
// rules gives a *domain.InvalidWaiverError, an item without change or project a *WaiverChangeMissingError.
func (s *Service) GrantWaiver(ctx context.Context, id domain.ItemID, gate, reason, author string, days int) (domain.Waiver, error) {
	const op = "grant a waiver"
	item, err := s.waiverItem(ctx, op, id)
	if err != nil {
		return domain.Waiver{}, err
	}
	if !hasChange(item) {
		return domain.Waiver{}, &WaiverChangeMissingError{Item: id}
	}
	w, err := domain.NewWaiver(id, item.Project(), item.Change(), gate, reason, author, days, s.Now())
	if err != nil {
		return domain.Waiver{}, err
	}
	if err := s.Waivers.Add(ctx, w); err != nil {
		return domain.Waiver{}, &StorageError{Op: op, Err: err}
	}
	return w, nil
}

// ListWaivers returns the waivers of the change of an item, newest first; an item without change or project has none.
func (s *Service) ListWaivers(ctx context.Context, id domain.ItemID) ([]domain.Waiver, error) {
	const op = "list the waivers of an item"
	item, err := s.waiverItem(ctx, op, id)
	if err != nil || !hasChange(item) {
		return nil, err
	}
	ws, err := s.Waivers.OfChange(ctx, item.Project(), item.Change())
	if err != nil {
		return nil, &StorageError{Op: op, Err: err}
	}
	return ws, nil
}

// withWaivers copies inputs without the names starting with nexus., then adds nexus.waivers: the registry lines of the
// waivers of change valid at s.Now(), in the order of OfChange, each ending with a newline. No valid waiver, no input.
func (s *Service) withWaivers(ctx context.Context, project, change string, inputs map[string]string) (map[string]string, error) {
	out := maps.Clone(inputs)
	if out == nil {
		out = map[string]string{}
	}
	maps.DeleteFunc(out, func(name, _ string) bool { return strings.HasPrefix(name, "nexus.") })
	if project == "" || change == "" || s.Waivers == nil {
		return out, nil
	}
	ws, err := s.Waivers.OfChange(ctx, project, change)
	if err != nil {
		return nil, &StorageError{Op: "read the waivers of a change", Err: err}
	}
	var lines strings.Builder
	for _, w := range ws {
		if w.Valid(s.Now()) {
			lines.WriteString(w.RegistryLine() + "\n")
		}
	}
	if lines.Len() > 0 {
		out["nexus.waivers"] = lines.String()
	}
	return out, nil
}

// reservedInput returns a *ReservedInputError for the first input whose name starts with nexus.: only the dashboard
// sets those.
func reservedInput(inputs map[string]string) error {
	for _, name := range slices.Sorted(maps.Keys(inputs)) {
		if strings.HasPrefix(name, "nexus.") {
			return &ReservedInputError{Input: name}
		}
	}
	return nil
}
