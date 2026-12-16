package application

import (
	"cmp"
	"context"
	"encoding/base64"
	"errors"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/gplanchat/susan/internal/projects/domain"
)

// ItemView is an item with its computed status.
type ItemView struct {
	Item   *domain.Item
	Status domain.Status
	// Blocked is the indicator, not a status.
	Blocked bool
	// StoppedForBudget is the mark of an item whose last run was cancelled for budget; the status ignores it.
	StoppedForBudget bool
	// Runs are the runs linked to the item, in link order, resumptions included. Never nil.
	Runs []domain.RunID
	// Progress is the progress of the change of the item; nil without change, without project, or without reader.
	Progress *ChangeProgress
	// Repository is the repository of the cluster forge the item works on, "owner/name"; "" for an item without project, a
	// project the directory does not list (yet), or a repository of an external forge.
	Repository string
	// Client is the owner of Repository, a user or an organisation of the forge; "" when Repository is.
	Client string
	// Milestone is the milestone the item is attached to; nil when none.
	Milestone *MilestoneView
	// Branch is the build branch of the item on the forge; nil when the forge holds none or the service has no Branches.
	Branch *BuildBranch
	// LastMerge is the record of the last merge link of the item; nil without merge link or without MergeRecords.
	LastMerge *MergeRecord
	// LastMergeAfter is MergeMainMoved when LastMerge has no outcome and the merge link before it on its branch reads
	// main_moved; "" otherwise.
	LastMergeAfter domain.MergeOutcome
	// Gated says whether the project of the item is gated.
	Gated bool
}

// ItemFilter narrows ListItems. Empty fields match everything; a list field matches any of its values.
type ItemFilter struct {
	Type   domain.ItemType
	Status domain.Status
	Parent domain.ItemID
	// IncludeClosed also lists the closed items, which the list leaves out otherwise.
	IncludeClosed bool
	// Clients and Repositories compare without case. An item without client matches no client.
	Clients      []string
	Repositories []string
	Priorities   []domain.Priority
	Milestone    MilestoneFilter
}

// MilestoneFilter selects the items of one milestone, or the items without milestone. The zero value matches every item.
type MilestoneFilter struct {
	set bool
	id  domain.MilestoneID
}

// MilestoneIs matches the items attached to the milestone id.
func MilestoneIs(id domain.MilestoneID) MilestoneFilter { return MilestoneFilter{set: true, id: id} }

// WithoutMilestone matches the items attached to no milestone.
func WithoutMilestone() MilestoneFilter { return MilestoneFilter{set: true, id: domain.NoMilestone} }

// everything says whether the filter lists every open item, the only list after which the progress reader may drop the rest.
func (f ItemFilter) everything() bool {
	return f.Type == "" && f.Status == "" && f.Parent == "" && !f.IncludeClosed && len(f.Clients) == 0 &&
		len(f.Repositories) == 0 && len(f.Priorities) == 0 && !f.Milestone.set
}

// keeps says whether an item passes the fields of the filter that need no status.
func (f ItemFilter) keeps(item *domain.Item, repository, client string) bool {
	switch {
	case f.Type != "" && item.Type() != f.Type,
		f.Parent != "" && item.Parent() != f.Parent,
		item.Closed() && !f.IncludeClosed,
		len(f.Clients) > 0 && !containsFold(f.Clients, client),
		len(f.Repositories) > 0 && !containsFold(f.Repositories, repository),
		len(f.Priorities) > 0 && !slices.Contains(f.Priorities, item.Priority()),
		f.Milestone.set && item.Milestone() != f.Milestone.id:
		return false
	}
	return true
}

// containsFold says whether value, not empty, is one of list without case.
func containsFold(list []string, value string) bool {
	return value != "" && slices.ContainsFunc(list, func(v string) bool { return strings.EqualFold(v, value) })
}

// PageRequest asks for a page of a list: at most Limit entries after Cursor, the NextCursor of the previous page. A zero
// Limit gives every entry.
type PageRequest struct {
	Limit  int
	Cursor string
}

// ItemPage is a page of the items. NextCursor is "" on the last page.
type ItemPage struct {
	Items      []ItemView
	NextCursor string
}

// NewItem is what a caller gives to create an item. The service sets the id and the creator.
type NewItem struct {
	Type        domain.ItemType
	Title       string
	Description string
	Priority    domain.Priority
	Parent      domain.ItemID
	Change      string
	BlockedBy   []domain.ItemID
	ExternalRef string
	Project     string
	Milestone   domain.MilestoneID // a milestone of the repository of the project; NoMilestone for none
}

// ItemChanges is what UpdateItem changes; a nil field stays as it is. Project applies first, so a milestone is checked against
// the repository of the new project.
type ItemChanges struct {
	Project   *string
	Priority  *domain.Priority
	Milestone *domain.MilestoneID // NoMilestone detaches the item
}

// CreateItem creates an item in the backlog. A person creates any type; an agent only a Bug or a Spike, within the cap of
// tickets for agents (AuthorizeCreation). The parent and the blockers must exist, and a parent chain must not loop.
func (s *Service) CreateItem(ctx context.Context, n NewItem, by domain.Creator) (ItemView, error) {
	if s.IDs == nil {
		return ItemView{}, &NotConfiguredError{Port: "IDs"}
	}
	agentCreated, err := s.agentCreated(ctx)
	if err != nil {
		return ItemView{}, err
	}
	if err := domain.AuthorizeCreation(n.Type, by, agentCreated, s.Settings.AgentTickets); err != nil {
		return ItemView{}, err
	}
	for _, ref := range append([]domain.ItemID{n.Parent}, n.BlockedBy...) {
		if ref == "" {
			continue
		}
		if _, found, err := s.Items.Find(ctx, ref); err != nil {
			return ItemView{}, &StorageError{Op: "create an item", Err: err}
		} else if !found {
			return ItemView{}, &ItemNotFoundError{ItemID: ref}
		}
	}
	item, err := domain.NewItem(domain.ItemSpec{
		ID: domain.ItemID(s.IDs.New()), Type: n.Type, Title: n.Title, Description: n.Description, Priority: n.Priority,
		Parent: n.Parent, Change: n.Change, BlockedBy: n.BlockedBy, Creator: by, ExternalRef: n.ExternalRef,
		Project: n.Project, Milestone: n.Milestone,
	})
	if err != nil {
		return ItemView{}, err
	}
	if err := s.checkMilestone(item); err != nil {
		return ItemView{}, err
	}
	if err := s.Items.Save(ctx, item); err != nil {
		return ItemView{}, &StorageError{Op: "create an item", Err: err}
	}
	return s.view(ctx, item)
}

func (s *Service) agentCreated(ctx context.Context) (int, error) {
	all, err := s.Items.All(ctx)
	if err != nil {
		return 0, &StorageError{Op: "count the tickets of agents", Err: err}
	}
	n := 0
	for _, i := range all {
		if i.Creator().Kind == domain.Agent {
			n++
		}
	}
	return n, nil
}

// ListItems returns the items that match the filter, ordered by priority then id, each with its computed status.
func (s *Service) ListItems(ctx context.Context, f ItemFilter) ([]ItemView, error) {
	page, err := s.ListItemsPage(ctx, f, PageRequest{})
	return page.Items, err
}

// ListItemsPage returns a page of the items that match the filter, ordered by priority then id. The cursor is the place of
// the last item of the previous page in that order, so an item created between two pages does not shift the next one. The
// progress of the changes is read for the items of the page only.
func (s *Service) ListItemsPage(ctx context.Context, f ItemFilter, p PageRequest) (ItemPage, error) {
	after, err := decodeCursor(p.Cursor)
	if err != nil {
		return ItemPage{}, err
	}
	out, err := s.matching(ctx, f)
	if err != nil {
		return ItemPage{}, err
	}
	sort.SliceStable(out, func(i, j int) bool { return listOrder(out[i].Item, out[j].Item) < 0 })
	if p.Cursor != "" {
		from, _ := slices.BinarySearchFunc(out, after, func(v ItemView, c itemCursor) int {
			return cmp.Or(cmp.Compare(v.Item.Priority(), c.priority), cmp.Compare(v.Item.ID(), c.id))
		})
		if from < len(out) && out[from].Item.Priority() == after.priority && out[from].Item.ID() == after.id {
			from++
		}
		out = out[from:]
	}
	next := ""
	if p.Limit > 0 && len(out) > p.Limit {
		out = out[:p.Limit]
		last := out[len(out)-1].Item
		next = encodeCursor(itemCursor{priority: last.Priority(), id: last.ID()})
	}
	s.readProgresses(ctx, out, f.everything() && p.Limit == 0)
	return ItemPage{Items: out, NextCursor: next}, nil
}

// matching gives the base view of every item that matches the filter, without progress, in no order.
func (s *Service) matching(ctx context.Context, f ItemFilter) ([]ItemView, error) {
	all, err := s.Items.All(ctx)
	if err != nil {
		return nil, &StorageError{Op: "list items", Err: err}
	}
	kept := make([]*domain.Item, 0, len(all))
	for _, item := range all {
		if repository, client := s.repositoryOf(item); f.keeps(item, repository, client) {
			kept = append(kept, item)
		}
	}
	// The status of an item reads the facts of its runs from the operator, one call after the other: read several items at once.
	views := make([]ItemView, len(kept))
	errs := make([]error, len(kept))
	sem := make(chan struct{}, progressBatch)
	var wg sync.WaitGroup
	for i, item := range kept {
		wg.Add(1)
		sem <- struct{}{}
		go func() {
			defer wg.Done()
			defer func() { <-sem }()
			views[i], errs[i] = s.baseView(ctx, item)
		}()
	}
	wg.Wait()
	for _, err := range errs {
		if err != nil {
			return nil, err
		}
	}
	out := make([]ItemView, 0, len(views))
	for _, v := range views {
		if f.Status == "" || v.Status == f.Status {
			out = append(out, v)
		}
	}
	return out, nil
}

func listOrder(a, b *domain.Item) int {
	return cmp.Or(cmp.Compare(a.Priority(), b.Priority()), cmp.Compare(a.ID(), b.ID()))
}

// itemCursor is the place of an item in the order of the list.
type itemCursor struct {
	priority domain.Priority
	id       domain.ItemID
}

func encodeCursor(c itemCursor) string {
	return base64.RawURLEncoding.EncodeToString([]byte(string(c.priority) + "\x00" + string(c.id)))
}

func decodeCursor(cursor string) (itemCursor, error) {
	if cursor == "" {
		return itemCursor{}, nil
	}
	raw, err := base64.RawURLEncoding.DecodeString(cursor)
	if err != nil {
		return itemCursor{}, &InvalidCursorError{Cursor: cursor, Err: err}
	}
	priority, id, ok := strings.Cut(string(raw), "\x00")
	p, known := domain.ParsePriority(priority)
	if !ok || !known || id == "" {
		return itemCursor{}, &InvalidCursorError{Cursor: cursor}
	}
	return itemCursor{priority: p, id: domain.ItemID(id)}, nil
}

// repositoryOf gives the repository of the forge an item works on and its owner, "" for both when there is none: the project
// of the item is a registered project with a repository of the cluster forge, or the "owner/name" of such a repository.
func (s *Service) repositoryOf(item *domain.Item) (repository, client string) {
	project := item.Project()
	if project == "" {
		return "", ""
	}
	if s.Directory != nil {
		ref, ok := s.Directory.Resolve(project)
		if !ok {
			return "", ""
		}
		repository = ref.Repository
	} else if IsRepositoryName(project) {
		repository = project
	}
	if repository == "" || domain.IsExternalRepository(repository) {
		return "", ""
	}
	client, _, _ = strings.Cut(repository, "/")
	return repository, client
}

// GetItem returns an item with its computed status and its requests.
func (s *Service) GetItem(ctx context.Context, id domain.ItemID) (ItemView, []*domain.Request, error) {
	item, found, err := s.Items.Find(ctx, id)
	if err != nil {
		return ItemView{}, nil, &StorageError{Op: "get an item", Err: err}
	}
	if !found {
		return ItemView{}, nil, &ItemNotFoundError{ItemID: id}
	}
	v, err := s.view(ctx, item)
	if err != nil {
		return ItemView{}, nil, err
	}
	requests, err := s.Requests.ByItem(ctx, id)
	if err != nil {
		return ItemView{}, nil, &StorageError{Op: "get an item", Err: err}
	}
	return v, requests, nil
}

const (
	progressDeadline = 5 * time.Second
	progressBatch    = 8
)

// progressContext detaches the forge reads from the request, so a closed page does not abort a read that fills the cache.
func (s *Service) progressContext(ctx context.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.WithoutCancel(ctx), progressDeadline)
}

func hasChange(item *domain.Item) bool { return item.Change() != "" && item.Project() != "" }

// readProgress reads the progress of the change of an item. A failed read, deadline included, gives an unknown progress.
func (s *Service) readProgress(ctx context.Context, item *domain.Item) *ChangeProgress {
	p, err := s.Progress.Progress(ctx, item.Project(), item.Change())
	if err != nil {
		root := err
		for next := errors.Unwrap(root); next != nil; next = errors.Unwrap(root) {
			root = next
		}
		s.logger().Warn("change progress unknown", "item", item.ID(), "error", err, "root", root.Error())
		return &ChangeProgress{Known: false, Reason: ForgeUnavailable}
	}
	return &p
}

// readProgresses fills the progress of the views, progressBatch reads at a time under one deadline. retain drops from the
// reader what no listed item names.
func (s *Service) readProgresses(ctx context.Context, views []ItemView, retain bool) {
	if s.Progress == nil {
		return
	}
	ctx, cancel := s.progressContext(ctx)
	defer cancel()
	sem := make(chan struct{}, progressBatch)
	var wg sync.WaitGroup
	keep := []ChangeRef{}
	for i := range views {
		item := views[i].Item
		if !hasChange(item) {
			continue
		}
		keep = append(keep, ChangeRef{Project: item.Project(), Change: item.Change()})
		wg.Add(1)
		sem <- struct{}{}
		go func() {
			defer wg.Done()
			defer func() { <-sem }()
			views[i].Progress = s.readProgress(ctx, item)
		}()
	}
	wg.Wait()
	if retain {
		s.Progress.Retain(keep)
	}
}

func (s *Service) view(ctx context.Context, item *domain.Item) (ItemView, error) {
	v, err := s.baseView(ctx, item)
	if err != nil || s.Progress == nil || !hasChange(item) {
		return v, err
	}
	pctx, cancel := s.progressContext(ctx)
	defer cancel()
	v.Progress = s.readProgress(pctx, item)
	return v, nil
}

func (s *Service) baseView(ctx context.Context, item *domain.Item) (ItemView, error) {
	c, err := s.Status(ctx, item.ID())
	if err != nil {
		return ItemView{}, err
	}
	runs := []domain.RunID{}
	var last *MergeRecord
	var after domain.MergeOutcome
	if s.Links != nil {
		linked, err := s.Links.LinksOf(ctx, item.ID())
		if err != nil {
			return ItemView{}, &StorageError{Op: "list the runs of an item", Err: err}
		}
		for _, l := range linked {
			runs = append(runs, l.Run)
		}
		if last, after, err = s.lastMerge(ctx, linked); err != nil {
			return ItemView{}, err
		}
	}
	repository, client := s.repositoryOf(item)
	v := ItemView{
		Item: item, Status: c.Status, Blocked: c.Blocked, StoppedForBudget: c.StoppedForBudget, Runs: runs, Repository: repository, Client: client,
		Milestone: s.milestoneOf(item, repository), LastMerge: last, LastMergeAfter: after, Gated: s.gated(item.Project()),
	}
	if s.Branches != nil {
		if b, ok := s.Branches.BuildBranch(item); ok {
			v.Branch = &b
		}
	}
	return v, nil
}

// milestoneOf gives the milestone of an item as the catalog knows it, unknown when the catalog does not list it.
func (s *Service) milestoneOf(item *domain.Item, repository string) *MilestoneView {
	id := item.Milestone()
	if id == domain.NoMilestone {
		return nil
	}
	if s.Catalog != nil && repository != "" {
		if m, ok := s.Catalog.Milestone(repository, id); ok {
			state := MilestoneOpen
			if m.Closed {
				state = MilestoneClosed
			}
			return &MilestoneView{ID: id, Title: m.Title, DueOn: m.DueOn, State: state, Late: m.Late(s.Now())}
		}
	}
	return &MilestoneView{ID: id, State: MilestoneUnknown}
}

// checkMilestone checks that the milestone of an item, if any, is one the forge lists in the repository of the item.
func (s *Service) checkMilestone(item *domain.Item) error {
	id := item.Milestone()
	if id == domain.NoMilestone {
		return nil
	}
	repository, _ := s.repositoryOf(item)
	if repository == "" || s.Catalog == nil {
		return &MilestoneUnknownError{Repository: repository, Milestone: id}
	}
	if _, ok := s.Catalog.Milestone(repository, id); !ok {
		return &MilestoneUnknownError{Repository: repository, Milestone: id}
	}
	return nil
}

// ConfirmItem moves an item from backlog to ready on your say-so, once its change passes the validation. The confirmation is
// recorded; the status itself stays computed.
func (s *Service) ConfirmItem(ctx context.Context, id domain.ItemID, by domain.Creator) (ItemView, error) {
	if s.Validator == nil || s.Confirmations == nil {
		return ItemView{}, &NotConfiguredError{Port: "Validator and Confirmations"}
	}
	item, found, err := s.Items.Find(ctx, id)
	if err != nil {
		return ItemView{}, &StorageError{Op: "confirm an item", Err: err}
	}
	if !found {
		return ItemView{}, &ItemNotFoundError{ItemID: id}
	}
	current, err := s.Status(ctx, id)
	if err != nil {
		return ItemView{}, err
	}
	valid := false
	if item.Change() != "" && by.Kind == domain.Human && current.Status == domain.Backlog {
		repository, _ := s.repositoryOf(item)
		if valid, err = s.Validator.Valid(ctx, repository, item.Change()); err != nil {
			var missing *ChangeRepositoryNotFoundError
			if errors.As(err, &missing) {
				return ItemView{}, &NoForgeRepositoryError{Item: id, Project: item.Project(), Err: err}
			}
			return ItemView{}, &StorageError{Op: "validate a change", Err: err}
		}
	}
	if err := domain.Confirm(item, current.Status, by, valid); err != nil {
		return ItemView{}, err
	}
	if err := s.Confirmations.Record(ctx, id, by, s.Now()); err != nil {
		return ItemView{}, &StorageError{Op: "confirm an item", Err: err}
	}
	s.publish(ctx, s.statusEvent(ctx, id))
	return s.view(ctx, item)
}

// AssignProject gives a project to an item that has none (Item.AssignProject).
func (s *Service) AssignProject(ctx context.Context, id domain.ItemID, project string) (ItemView, error) {
	return s.UpdateItem(ctx, id, ItemChanges{Project: &project})
}

// UpdateItem gives a project to an item that has none, changes its priority, and attaches it to a milestone of its repository
// or detaches it. Nothing is saved when one change is refused.
func (s *Service) UpdateItem(ctx context.Context, id domain.ItemID, c ItemChanges) (ItemView, error) {
	return s.editItem(ctx, id, "update an item", func(item *domain.Item) error {
		if c.Project != nil {
			if err := item.AssignProject(*c.Project); err != nil {
				return err
			}
		}
		if c.Priority != nil {
			if err := item.SetPriority(*c.Priority); err != nil {
				return err
			}
		}
		if c.Milestone != nil {
			if err := item.AttachMilestone(*c.Milestone); err != nil {
				return err
			}
			return s.checkMilestone(item)
		}
		return nil
	})
}

// CloseItem closes an item now, with an optional reason. The lists leave it out; its detail still reads.
func (s *Service) CloseItem(ctx context.Context, id domain.ItemID, reason string) (ItemView, error) {
	return s.editItem(ctx, id, "close an item", func(item *domain.Item) error { return item.Close(s.Now(), reason) })
}

// editItem finds the item, applies edit, saves it and tells the pages that follow the items.
func (s *Service) editItem(ctx context.Context, id domain.ItemID, op string, edit func(*domain.Item) error) (ItemView, error) {
	item, found, err := s.Items.Find(ctx, id)
	if err != nil {
		return ItemView{}, &StorageError{Op: op, Err: err}
	}
	if !found {
		return ItemView{}, &ItemNotFoundError{ItemID: id}
	}
	if err := edit(item); err != nil {
		return ItemView{}, err
	}
	if err := s.Items.Save(ctx, item); err != nil {
		return ItemView{}, &StorageError{Op: op, Err: err}
	}
	s.publish(ctx, s.statusEvent(ctx, id))
	return s.view(ctx, item)
}

// ConfirmationFacts is the FactSource that gives Confirmed from the recorded confirmations.
type ConfirmationFacts struct{ Confirmations Confirmations }

func (c ConfirmationFacts) Facts(ctx context.Context, item *domain.Item) (domain.Evidence, error) {
	ok, err := c.Confirmations.Confirmed(ctx, item.ID())
	if err != nil {
		return domain.Evidence{}, err
	}
	return domain.Evidence{Confirmed: ok}, nil
}

// ListRequests returns the requests in the given state (all when empty), optionally of one item, by deadline then id.
func (s *Service) ListRequests(ctx context.Context, state domain.RequestState, item domain.ItemID) ([]*domain.Request, error) {
	var (
		list []*domain.Request
		err  error
	)
	if item != "" {
		list, err = s.Requests.ByItem(ctx, item)
	} else if state == domain.RequestOpen {
		list, err = s.Requests.Open(ctx)
	} else {
		list, err = s.allRequests(ctx)
	}
	if err != nil {
		return nil, &StorageError{Op: "list requests", Err: err}
	}
	out := list[:0:0]
	for _, q := range list {
		if state == "" || q.State() == state {
			out = append(out, q)
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		if !out[i].Deadline().Equal(out[j].Deadline()) {
			return out[i].Deadline().Before(out[j].Deadline())
		}
		return out[i].ID() < out[j].ID()
	})
	return out, nil
}

func (s *Service) allRequests(ctx context.Context) ([]*domain.Request, error) {
	items, err := s.Items.All(ctx)
	if err != nil {
		return nil, err
	}
	var all []*domain.Request
	for _, i := range items {
		rs, err := s.Requests.ByItem(ctx, i.ID())
		if err != nil {
			return nil, err
		}
		all = append(all, rs...)
	}
	return all, nil
}

// GetRequest returns a request.
func (s *Service) GetRequest(ctx context.Context, id domain.RequestID) (*domain.Request, error) {
	q, found, err := s.Requests.Find(ctx, id)
	if err != nil {
		return nil, &StorageError{Op: "get a request", Err: err}
	}
	if !found {
		return nil, &RequestNotFoundError{RequestID: id}
	}
	return q, nil
}
