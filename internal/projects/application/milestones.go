package application

import (
	"cmp"
	"context"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/gplanchat/susan/internal/projects/domain"
)

// ForgeMilestone is a milestone of a repository of the forge. DueOn is zero when the milestone has no due date.
type ForgeMilestone struct {
	ID     domain.MilestoneID
	Title  string
	DueOn  time.Time
	Closed bool
}

// Late says whether the due date has passed at now and the milestone is still open.
func (m ForgeMilestone) Late(now time.Time) bool {
	return !m.Closed && !m.DueOn.IsZero() && m.DueOn.Before(now)
}

// MilestoneLister is the driven port that lists the milestones of a repository of the forge, open and closed.
type MilestoneLister interface {
	Milestones(ctx context.Context, repository string) ([]ForgeMilestone, error)
}

// OrganizationLister is the driven port that lists the organisations of the forge, by name: every other owner is a user.
type OrganizationLister interface {
	Organizations(ctx context.Context) ([]string, error)
}

// MilestoneState is the state of the milestone of an item. MilestoneUnknown is a milestone the last read of the forge did not
// list.
type MilestoneState string

const (
	MilestoneOpen    MilestoneState = "open"
	MilestoneClosed  MilestoneState = "closed"
	MilestoneUnknown MilestoneState = "unknown"
)

// MilestoneView is the milestone an item is attached to, as the catalog knows it.
type MilestoneView struct {
	ID    domain.MilestoneID
	Title string
	DueOn time.Time // zero without due date
	State MilestoneState
	Late  bool
}

// MilestoneList is the milestones of a repository, by due date (none last) then title, and how current the catalog is.
type MilestoneList struct {
	Milestones  []ForgeMilestone
	State       RepositoriesState
	RefreshedAt time.Time
}

// OwnerKind is what an owner of repositories is on the forge. KindUnknown when the forge did not tell.
type OwnerKind string

const (
	KindUnknown  OwnerKind = ""
	User         OwnerKind = "user"
	Organization OwnerKind = "organization"
)

// Owner is an owner of repositories of the forge: Name as the forge spells it, its kind, how many repositories it holds, and
// when the last of them was updated (zero when the forge did not tell).
type Owner struct {
	Name         string
	Kind         OwnerKind
	Repositories int
	UpdatedAt    time.Time
}

// milestoneReads bounds the reads of milestones running at once during a refresh.
const milestoneReads = 8

// readMilestones reads the milestones of every repository, milestoneReads at a time. A repository whose read fails keeps the
// milestones of previous, and the failure is logged: the list of the repositories stays good without them.
func (c *RepositoryCatalog) readMilestones(ctx context.Context, repositories []ForgeRepository, previous map[string][]ForgeMilestone) map[string][]ForgeMilestone {
	out := make(map[string][]ForgeMilestone, len(repositories))
	if c.Milestones == nil {
		return out
	}
	var (
		mu  sync.Mutex
		wg  sync.WaitGroup
		sem = make(chan struct{}, milestoneReads)
	)
	for _, r := range repositories {
		key := strings.ToLower(r.FullName)
		wg.Add(1)
		sem <- struct{}{}
		go func() {
			defer wg.Done()
			defer func() { <-sem }()
			list, err := c.Milestones.Milestones(ctx, r.FullName)
			if err != nil {
				c.Log.WarnContext(ctx, "milestones of a repository not read", "repository", r.FullName, "error", err)
				list = previous[key]
			}
			sorted := slices.Clone(list)
			slices.SortFunc(sorted, milestoneOrder)
			mu.Lock()
			out[key] = sorted
			mu.Unlock()
		}()
	}
	wg.Wait()
	return out
}

// milestoneOrder sorts by due date, earliest first and none last, then by title and id.
func milestoneOrder(a, b ForgeMilestone) int {
	switch {
	case a.DueOn.IsZero() != b.DueOn.IsZero():
		if a.DueOn.IsZero() {
			return 1
		}
		return -1
	case !a.DueOn.Equal(b.DueOn):
		return a.DueOn.Compare(b.DueOn)
	}
	return cmp.Or(cmp.Compare(a.Title, b.Title), cmp.Compare(a.ID, b.ID))
}

// readOrganizations reads the names of the organisations, in lower case. On failure the previous set stays, nil when none was
// ever read: the kind of the owners is then unknown.
func (c *RepositoryCatalog) readOrganizations(ctx context.Context, previous map[string]bool) map[string]bool {
	if c.Organizations == nil {
		return nil
	}
	names, err := c.Organizations.Organizations(ctx)
	if err != nil {
		c.Log.WarnContext(ctx, "organisations of the forge not read", "error", err)
		return previous
	}
	out := make(map[string]bool, len(names))
	for _, n := range names {
		out[strings.ToLower(n)] = true
	}
	return out
}

// MilestonesOf gives the milestones of a repository, without case. found is false when the catalog lists the repositories and
// not this one; a catalog never read answers an empty, unavailable list.
func (c *RepositoryCatalog) MilestonesOf(repository string) (MilestoneList, bool) {
	state, at := c.state()
	out := MilestoneList{Milestones: []ForgeMilestone{}, State: state, RefreshedAt: at}
	v := c.view.Load()
	if state == RepositoriesUnavailable || v == nil {
		return out, true
	}
	if !slices.ContainsFunc(v.repositories, func(r ForgeRepository) bool { return strings.EqualFold(r.FullName, repository) }) {
		return out, false
	}
	out.Milestones = append(out.Milestones, v.milestones[strings.ToLower(repository)]...)
	return out, true
}

// Milestone gives a milestone of a repository, false when the last read did not list it there.
func (c *RepositoryCatalog) Milestone(repository string, id domain.MilestoneID) (ForgeMilestone, bool) {
	v := c.view.Load()
	if v == nil {
		return ForgeMilestone{}, false
	}
	for _, m := range v.milestones[strings.ToLower(repository)] {
		if m.ID == id {
			return m, true
		}
	}
	return ForgeMilestone{}, false
}

// Owners gives the owners of the repositories, once each without case, sorted by name without case.
func (c *RepositoryCatalog) Owners() []Owner {
	v := c.view.Load()
	if v == nil {
		return nil
	}
	byKey := map[string]*Owner{}
	var keys []string
	for _, r := range v.repositories {
		key := strings.ToLower(r.Owner)
		o, ok := byKey[key]
		if !ok {
			o = &Owner{Name: r.Owner, Kind: KindUnknown}
			if v.organizations != nil {
				o.Kind = User
				if v.organizations[key] {
					o.Kind = Organization
				}
			}
			byKey[key] = o
			keys = append(keys, key)
		}
		o.Repositories++
		if r.UpdatedAt.After(o.UpdatedAt) {
			o.UpdatedAt = r.UpdatedAt
		}
	}
	slices.Sort(keys)
	out := make([]Owner, len(keys))
	for k, key := range keys {
		out[k] = *byKey[key]
	}
	return out
}

// OwnerMilestones gives the milestones of every repository of an owner, without case, with the repository of each.
func (c *RepositoryCatalog) OwnerMilestones(owner string) map[string][]ForgeMilestone {
	v := c.view.Load()
	out := map[string][]ForgeMilestone{}
	if v == nil {
		return out
	}
	for _, r := range v.repositories {
		if strings.EqualFold(r.Owner, owner) {
			out[r.FullName] = v.milestones[strings.ToLower(r.FullName)]
		}
	}
	return out
}

// MilestoneUnknownError means the milestone given to an item is not a milestone of its repository as the forge listed it at
// the last read, or the item has no repository.
type MilestoneUnknownError struct {
	Repository string
	Milestone  domain.MilestoneID
}

func (*MilestoneUnknownError) Error() string {
	return "The milestone is not a milestone of the repository of the item."
}
