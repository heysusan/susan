// Package memory holds the in-memory adapters of the projects ports, for the tests of the application. They pass the same
// contract suite as the SQLite adapter.
package memory

import (
	"context"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/gplanchat/susan/internal/projects/application"
	"github.com/gplanchat/susan/internal/projects/domain"
)

// DuplicateRequestError means a request already exists for this run and question id.
type DuplicateRequestError struct {
	Run        domain.RunID
	QuestionID string
}

func (*DuplicateRequestError) Error() string {
	return "A request already exists for this run and this question."
}

// Store holds items, requests and state files behind one lock.
type Store struct {
	mu        sync.Mutex
	items     map[domain.ItemID]*domain.Item
	requests  map[domain.RequestID]*domain.Request
	states    map[domain.RunID][]byte
	removals  map[domain.RunID]time.Time
	confirmed map[domain.ItemID]domain.Creator
	links     []runLink         // in the order they were linked
	favorites map[string]string // owner in lower case -> the first spelling added
	waivers   []domain.Waiver   // in the order they were added
	events    map[string][]domain.GateEvent
}

type runLink struct {
	run, root domain.RunID
	item      domain.ItemID
	kind      domain.RunKind
	merge     application.MergeRecord // ponytail: Branch == "" means no merge record
}

func New() *Store {
	return &Store{
		items: map[domain.ItemID]*domain.Item{}, requests: map[domain.RequestID]*domain.Request{},
		states: map[domain.RunID][]byte{}, removals: map[domain.RunID]time.Time{}, confirmed: map[domain.ItemID]domain.Creator{},
	}
}

func (s *Store) Items() *ItemRepository        { return &ItemRepository{s} }
func (s *Store) Requests() *RequestRepository  { return &RequestRepository{s} }
func (s *Store) States() *StateStore           { return &StateStore{s} }
func (s *Store) Confirmations() *Confirmations { return &Confirmations{s} }
func (s *Store) Links() *RunLinks              { return &RunLinks{s} }

var (
	_ application.ItemRepository    = (*ItemRepository)(nil)
	_ application.RequestRepository = (*RequestRepository)(nil)
	_ application.StateStore        = (*StateStore)(nil)
	_ application.Confirmations     = (*Confirmations)(nil)
	_ application.RunLinks          = (*RunLinks)(nil)
	_ application.FavoriteClients   = (*FavoriteClients)(nil)
	_ application.WaiverRepository  = (*WaiverRepository)(nil)
)

// WaiverRepository holds the waivers in memory.
type WaiverRepository struct{ s *Store }

// Waivers returns the waiver repository of the store.
func (s *Store) Waivers() *WaiverRepository { return &WaiverRepository{s} }

// Add records a waiver.
func (r *WaiverRepository) Add(_ context.Context, w domain.Waiver) error {
	r.s.mu.Lock()
	defer r.s.mu.Unlock()
	r.s.waivers = append(r.s.waivers, w)
	return nil
}

// OfChange returns the waivers of a change of a project, newest added first.
func (r *WaiverRepository) OfChange(_ context.Context, project, change string) ([]domain.Waiver, error) {
	r.s.mu.Lock()
	defer r.s.mu.Unlock()
	var out []domain.Waiver
	for i := len(r.s.waivers) - 1; i >= 0; i-- {
		if w := r.s.waivers[i]; w.Project == project && w.Change == change {
			out = append(out, w)
		}
	}
	return out, nil
}

type ItemRepository struct{ s *Store }

func (r *ItemRepository) Save(_ context.Context, item *domain.Item) error {
	r.s.mu.Lock()
	defer r.s.mu.Unlock()
	r.s.items[item.ID()] = item
	return nil
}

func (r *ItemRepository) Find(_ context.Context, id domain.ItemID) (*domain.Item, bool, error) {
	r.s.mu.Lock()
	defer r.s.mu.Unlock()
	item, ok := r.s.items[id]
	return item, ok, nil
}

func (r *ItemRepository) All(context.Context) ([]*domain.Item, error) {
	return r.filter(func(*domain.Item) bool { return true }), nil
}

func (r *ItemRepository) ByParent(_ context.Context, parent domain.ItemID) ([]*domain.Item, error) {
	return r.filter(func(i *domain.Item) bool { return i.Parent() == parent }), nil
}

func (r *ItemRepository) filter(keep func(*domain.Item) bool) []*domain.Item {
	r.s.mu.Lock()
	defer r.s.mu.Unlock()
	var out []*domain.Item
	for _, i := range r.s.items {
		if keep(i) {
			out = append(out, i)
		}
	}
	sort.Slice(out, func(a, b int) bool { return out[a].ID() < out[b].ID() })
	return out
}

type RequestRepository struct{ s *Store }

func (r *RequestRepository) Deposit(_ context.Context, q *domain.Request, state []byte) error {
	r.s.mu.Lock()
	defer r.s.mu.Unlock()
	for _, other := range r.s.requests {
		if other.Run() == q.Run() && other.QuestionID() == q.QuestionID() {
			return &DuplicateRequestError{Run: q.Run(), QuestionID: q.QuestionID()}
		}
	}
	r.s.requests[q.ID()] = q
	if _, kept := r.s.states[q.Run()]; len(state) > 0 || !kept {
		r.s.states[q.Run()] = append([]byte(nil), state...)
	}
	delete(r.s.removals, q.Run())
	return nil
}

func (r *RequestRepository) Save(_ context.Context, q *domain.Request) error {
	r.s.mu.Lock()
	defer r.s.mu.Unlock()
	r.s.requests[q.ID()] = q
	return nil
}

func (r *RequestRepository) Find(_ context.Context, id domain.RequestID) (*domain.Request, bool, error) {
	r.s.mu.Lock()
	defer r.s.mu.Unlock()
	q, ok := r.s.requests[id]
	return q, ok, nil
}

func (r *RequestRepository) FindByQuestion(_ context.Context, run domain.RunID, questionID string) (*domain.Request, bool, error) {
	found := r.filter(func(q *domain.Request) bool { return q.Run() == run && q.QuestionID() == questionID })
	if len(found) == 0 {
		return nil, false, nil
	}
	return found[0], true, nil
}

func (r *RequestRepository) Open(context.Context) ([]*domain.Request, error) {
	return r.filter(func(q *domain.Request) bool { return q.State() == domain.RequestOpen }), nil
}

func (r *RequestRepository) ByItem(_ context.Context, item domain.ItemID) ([]*domain.Request, error) {
	return r.filter(func(q *domain.Request) bool { return q.Item() == item }), nil
}

func (r *RequestRepository) ByRun(_ context.Context, run domain.RunID) ([]*domain.Request, error) {
	out := r.filter(func(q *domain.Request) bool { return q.Run() == run })
	sort.Slice(out, func(a, b int) bool { return out[a].Sequence() < out[b].Sequence() })
	return out, nil
}

func (r *RequestRepository) filter(keep func(*domain.Request) bool) []*domain.Request {
	r.s.mu.Lock()
	defer r.s.mu.Unlock()
	var out []*domain.Request
	for _, q := range r.s.requests {
		if keep(q) {
			out = append(out, q)
		}
	}
	sort.Slice(out, func(a, b int) bool { return out[a].ID() < out[b].ID() })
	return out
}

type StateStore struct{ s *Store }

func (st *StateStore) State(_ context.Context, run domain.RunID) ([]byte, bool, error) {
	st.s.mu.Lock()
	defer st.s.mu.Unlock()
	data, ok := st.s.states[run]
	return append([]byte(nil), data...), ok, nil
}

func (st *StateStore) Put(_ context.Context, run domain.RunID, data []byte) error {
	st.s.mu.Lock()
	defer st.s.mu.Unlock()
	st.s.states[run] = append([]byte(nil), data...)
	delete(st.s.removals, run)
	return nil
}

func (st *StateStore) Expire(_ context.Context, run domain.RunID, at time.Time) error {
	st.s.mu.Lock()
	defer st.s.mu.Unlock()
	st.s.removals[run] = at
	return nil
}

// Purge removes the state files whose removal time has passed, as the SQLite adapter does.
func (st *StateStore) Purge(_ context.Context, now time.Time) (int64, error) {
	st.s.mu.Lock()
	defer st.s.mu.Unlock()
	var n int64
	for run, at := range st.s.removals {
		if !at.After(now) {
			delete(st.s.states, run)
			delete(st.s.removals, run)
			n++
		}
	}
	return n, nil
}

type Confirmations struct{ s *Store }

func (c *Confirmations) Confirmed(_ context.Context, id domain.ItemID) (bool, error) {
	c.s.mu.Lock()
	defer c.s.mu.Unlock()
	_, ok := c.s.confirmed[id]
	return ok, nil
}

func (c *Confirmations) Record(_ context.Context, id domain.ItemID, by domain.Creator, _ time.Time) error {
	c.s.mu.Lock()
	defer c.s.mu.Unlock()
	if _, ok := c.s.confirmed[id]; !ok {
		c.s.confirmed[id] = by
	}
	return nil
}

// RunLinks keeps the item and the chain of each run.
type RunLinks struct{ s *Store }

func (l *RunLinks) Link(_ context.Context, run domain.RunID, item domain.ItemID, root domain.RunID, kind domain.RunKind) error {
	l.s.mu.Lock()
	defer l.s.mu.Unlock()
	for _, k := range l.s.links {
		if k.run == run {
			return nil
		}
	}
	l.s.links = append(l.s.links, runLink{run: run, item: item, root: root, kind: kind})
	return nil
}

func (l *RunLinks) ItemOf(_ context.Context, run domain.RunID) (domain.ItemID, bool, error) {
	l.s.mu.Lock()
	defer l.s.mu.Unlock()
	for _, k := range l.s.links {
		if k.run == run {
			return k.item, true, nil
		}
	}
	return "", false, nil
}

func (l *RunLinks) Root(_ context.Context, run domain.RunID) (domain.RunID, bool, error) {
	l.s.mu.Lock()
	defer l.s.mu.Unlock()
	for _, k := range l.s.links {
		if k.run == run {
			return k.root, true, nil
		}
	}
	return "", false, nil
}

func (l *RunLinks) Latest(_ context.Context, root domain.RunID) (domain.RunID, bool, error) {
	l.s.mu.Lock()
	defer l.s.mu.Unlock()
	for i := len(l.s.links) - 1; i >= 0; i-- {
		if l.s.links[i].root == root {
			return l.s.links[i].run, true, nil
		}
	}
	return "", false, nil
}

// Classify writes kind on the link of run when that link has an empty kind.
func (l *RunLinks) Classify(_ context.Context, run domain.RunID, kind domain.RunKind) error {
	l.s.mu.Lock()
	defer l.s.mu.Unlock()
	for i := range l.s.links {
		if l.s.links[i].run == run && l.s.links[i].kind == "" {
			l.s.links[i].kind = kind
		}
	}
	return nil
}

func (l *RunLinks) LinksOf(_ context.Context, item domain.ItemID) ([]application.RunLink, error) {
	l.s.mu.Lock()
	defer l.s.mu.Unlock()
	out := []application.RunLink{}
	for _, k := range l.s.links {
		if k.item == item {
			out = append(out, application.RunLink{Run: k.run, Kind: k.kind})
		}
	}
	return out, nil
}

// FavoriteClients implements application.FavoriteClients in memory.
type FavoriteClients struct{ s *Store }

func (s *Store) Favorites() *FavoriteClients { return &FavoriteClients{s} }

func (f *FavoriteClients) Add(_ context.Context, owner string, _ time.Time) error {
	f.s.mu.Lock()
	defer f.s.mu.Unlock()
	if f.s.favorites == nil {
		f.s.favorites = map[string]string{}
	}
	if _, ok := f.s.favorites[strings.ToLower(owner)]; !ok {
		f.s.favorites[strings.ToLower(owner)] = owner
	}
	return nil
}

// BeginMerge writes the branch, the head, the base, the image and the attempt of the merge run, and appends e.
func (l *RunLinks) BeginMerge(_ context.Context, run domain.RunID, branch, head, base, image string, attempt int, e domain.GateEvent) error {
	l.s.mu.Lock()
	defer l.s.mu.Unlock()
	for i := range l.s.links {
		if k := &l.s.links[i]; k.run == run {
			k.merge.Run, k.merge.Item, k.merge.Branch, k.merge.Head = k.run, k.item, branch, head
			k.merge.Base, k.merge.Image, k.merge.Attempt = base, image, attempt
		}
	}
	l.s.append(e)
	return nil
}

// append gives e the next version of its stream and keeps it; the caller holds the lock. An event with no stream is
// not kept.
func (s *Store) append(e domain.GateEvent) {
	if e.Stream == "" {
		return
	}
	if s.events == nil {
		s.events = map[string][]domain.GateEvent{}
	}
	e.Version = len(s.events[e.Stream]) + 1
	e.Paths = slices.Clone(e.Paths)
	s.events[e.Stream] = append(s.events[e.Stream], e)
}

func (f *FavoriteClients) Remove(_ context.Context, owner string) error {
	f.s.mu.Lock()
	defer f.s.mu.Unlock()
	delete(f.s.favorites, strings.ToLower(owner))
	return nil
}

func (f *FavoriteClients) All(context.Context) ([]string, error) {
	f.s.mu.Lock()
	defer f.s.mu.Unlock()
	out := make([]string, 0, len(f.s.favorites))
	for _, owner := range f.s.favorites {
		out = append(out, owner)
	}
	sort.Slice(out, func(i, j int) bool { return strings.ToLower(out[i]) < strings.ToLower(out[j]) })
	return out, nil
}

// RecordMerge writes the outcome of r and appends e on a merge record that has no outcome yet or reads verified while
// r does not.
func (l *RunLinks) RecordMerge(_ context.Context, run domain.RunID, r application.MergeRecord, e domain.GateEvent) (bool, error) {
	l.s.mu.Lock()
	defer l.s.mu.Unlock()
	for i := range l.s.links {
		k := &l.s.links[i]
		if k.run == run && k.merge.Branch != "" && takesOutcome(k.merge.Outcome, r.Outcome) {
			k.merge.Outcome, k.merge.PullRequest, k.merge.Commit, k.merge.ForgeStatus = r.Outcome, r.PullRequest, r.Commit, r.ForgeStatus
			l.s.append(e)
			return true, nil
		}
	}
	return false, nil
}

func (l *RunLinks) MergeOf(_ context.Context, run domain.RunID) (application.MergeRecord, bool, error) {
	l.s.mu.Lock()
	defer l.s.mu.Unlock()
	for _, k := range l.s.links {
		if k.run == run && k.merge.Branch != "" {
			return k.merge, true, nil
		}
	}
	return application.MergeRecord{}, false, nil
}

// takesOutcome tells whether a record that reads current takes the outcome next.
func takesOutcome(current, next domain.MergeOutcome) bool {
	return current == "" || (current == domain.MergeVerified && next != domain.MergeVerified)
}

// PendingMerges lists the merge records without a final outcome in link order.
func (l *RunLinks) PendingMerges(context.Context) ([]application.MergeRecord, error) {
	l.s.mu.Lock()
	defer l.s.mu.Unlock()
	out := []application.MergeRecord{}
	for _, k := range l.s.links {
		if k.merge.Branch != "" && (k.merge.Outcome == "" || k.merge.Outcome == domain.MergeVerified) {
			out = append(out, k.merge)
		}
	}
	return out, nil
}

// Append appends e to its stream with the next version.
func (l *RunLinks) Append(_ context.Context, e domain.GateEvent) error {
	l.s.mu.Lock()
	defer l.s.mu.Unlock()
	l.s.append(e)
	return nil
}

// Stream reads the events of stream in version order.
func (l *RunLinks) Stream(_ context.Context, stream string) ([]domain.GateEvent, error) {
	l.s.mu.Lock()
	defer l.s.mu.Unlock()
	out := slices.Clone(l.s.events[stream])
	for i := range out {
		out[i].Paths = slices.Clone(out[i].Paths)
	}
	return out, nil
}
