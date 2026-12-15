package application

import (
	"context"
	"slices"

	"github.com/gplanchat/susan/internal/projects/domain"
)

// RunOrder is a run to start for a project, with the item it works on when the caller names one. Requester is the person
// the order names, without authentication; it becomes the creator of an implicit item.
type RunOrder struct {
	Project, Workflow string
	Inputs            map[string]string
	Item              domain.ItemID
	Requester         string
}

// StartedRun is the run the operator started, the item it is linked to, and whether that item was created for it.
type StartedRun struct {
	Run         OperatorRun
	Item        domain.ItemID
	ItemCreated bool
}

const startOp = "start a run"

// StartRunFor starts a run and links it to the item of the order, or to the implicit item of its project and change. The
// checks run before the start, so that a refused order starts nothing; the item is resolved again after the start, under
// s.starting, and only then created or changed.
func (s *Service) StartRunFor(ctx context.Context, order RunOrder) (StartedRun, error) {
	if s.Runs == nil || s.Links == nil {
		return StartedRun{}, &StorageError{Op: startOp, Err: errNoRunStarter}
	}
	if err := reservedInput(order.Inputs); err != nil {
		return StartedRun{}, err
	}
	change := order.Inputs["change"]
	if err := checkDrafting(order.Workflow, order.Inputs); err != nil {
		return StartedRun{}, err
	}
	waived := change
	if order.Item != "" {
		item, err := s.givenItem(ctx, order.Item, order.Project, change)
		if err != nil {
			return StartedRun{}, err
		}
		if waived == "" {
			waived = item.Change()
		}
	} else if change != "" {
		ids, err := s.candidates(ctx, order.Project, change)
		if err != nil {
			return StartedRun{}, err
		}
		if len(ids) > 1 {
			return StartedRun{}, &ItemAmbiguousError{Change: change, Items: ids}
		}
	}
	created := false
	resolve := func(ctx context.Context, _ domain.RunID) (domain.ItemID, error) {
		s.starting.Lock()
		defer s.starting.Unlock()
		if order.Item != "" {
			item, err := s.givenItem(ctx, order.Item, order.Project, change)
			if err != nil {
				return "", err
			}
			if adopted := item.AdoptProject(order.Project); item.AdoptChange(change) || adopted {
				if err := s.Items.Save(ctx, item); err != nil {
					return "", &StorageError{Op: startOp, Err: err}
				}
			}
			return item.ID(), nil
		}
		if change != "" {
			ids, err := s.candidates(ctx, order.Project, change)
			if err != nil {
				return "", err
			}
			if len(ids) > 1 {
				return "", &ItemAmbiguousError{Change: change, Items: ids}
			}
			if len(ids) == 1 {
				return ids[0], nil
			}
		}
		title, name := order.Workflow, order.Requester
		if change != "" {
			title += " " + change
		}
		if name == "" {
			name = "susan"
		}
		view, err := s.CreateItem(ctx, NewItem{Type: domain.Task, Title: title, Priority: domain.P2, Change: change, Project: order.Project},
			domain.Creator{Kind: domain.Human, Name: name})
		if err != nil {
			return "", err
		}
		created = true
		return view.Item.ID(), nil
	}
	inputs, err := s.withWaivers(ctx, order.Project, waived, order.Inputs)
	if err != nil {
		return StartedRun{}, err
	}
	run, item, err := s.startAndLink(ctx, StartSpec{Project: order.Project, Workflow: order.Workflow, Inputs: inputs}, resolve)
	if err != nil {
		return StartedRun{}, err
	}
	return StartedRun{Run: run, Item: item, ItemCreated: created}, nil
}

// draftingWorkflow is the drafting workflow of pack openspec-tdd, the only one whose change name must be typed.
const draftingWorkflow = "openspec-tdd/flow-propose"

// checkDrafting returns a *domain.UntypedChangeNameError when workflow drafts a change whose name is empty or untyped.
func checkDrafting(workflow string, inputs map[string]string) error {
	if workflow != draftingWorkflow {
		return nil
	}
	return domain.CheckDraftingName(inputs["change"])
}

// givenItem reads the item an order names and checks that it does not belong to another project or change.
func (s *Service) givenItem(ctx context.Context, id domain.ItemID, project, change string) (*domain.Item, error) {
	item, found, err := s.Items.Find(ctx, id)
	if err != nil {
		return nil, &StorageError{Op: startOp, Err: err}
	}
	if !found {
		return nil, &ItemNotFoundError{ItemID: id}
	}
	if differ(item.Project(), project) || differ(item.Change(), change) {
		return nil, &ItemMismatchError{Item: id}
	}
	return item, nil
}

func differ(a, b string) bool { return a != "" && b != "" && a != b }

// candidates lists, sorted, the ids of the open items of project for change: a closed item is no longer worked on.
func (s *Service) candidates(ctx context.Context, project, change string) ([]domain.ItemID, error) {
	all, err := s.Items.All(ctx)
	if err != nil {
		return nil, &StorageError{Op: startOp, Err: err}
	}
	var ids []domain.ItemID
	for _, item := range all {
		if item.Project() == project && item.Change() == change && !item.Closed() {
			ids = append(ids, item.ID())
		}
	}
	slices.Sort(ids)
	return ids, nil
}
