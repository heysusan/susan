package application

import (
	"cmp"
	"context"
	"log/slog"
	"slices"
	"strings"
	"sync/atomic"
	"time"
)

// RepositoriesState tells how current the list of the repositories is.
type RepositoriesState string

const (
	RepositoriesFresh       RepositoriesState = "fresh"
	RepositoriesStale       RepositoriesState = "stale"       // the last read failed, or the list is older than StaleAfter
	RepositoriesUnavailable RepositoriesState = "unavailable" // never read: no forge, or every read failed so far
)

// Bounds of a page of the list of the repositories.
const (
	DefaultRepositoryLimit = 50
	MaxRepositoryLimit     = 500
)

// RepositoryFilter selects a page of the repositories. Query matches a part of the full name and Owner the owner, both without
// case; Page starts at 1. Zero values take the defaults.
type RepositoryFilter struct {
	Query, Owner string
	Limit, Page  int
}

// RepositoryEntry is a repository of the forge and the registered cluster project that holds it, "" when none does yet.
type RepositoryEntry struct {
	ForgeRepository
	Project string
}

// RepositoryList is a page of the repositories, sorted by full name, and how current the whole list is.
type RepositoryList struct {
	Repositories []RepositoryEntry
	Total        int // repositories that match the filter, on every page
	Page, Limit  int
	RefreshedAt  time.Time // zero when never read
	State        RepositoriesState
}

// RepositoryCatalog keeps the last list of the repositories read from Lister and answers from it. A failed read keeps the last
// list. Lister nil leaves the list unavailable, as for a dashboard without forge.
type RepositoryCatalog struct {
	Lister     RepositoryLister
	Directory  *ProjectDirectory // gives the registered project of a repository; nil gives none
	Now        func() time.Time
	StaleAfter time.Duration // age past which the list counts as stale; 0 means only a failed read does
	Log        *slog.Logger
	// Milestones, when set, reads the milestones of every repository at each refresh; Organizations, when set, the
	// organisations, which tell the kind of an owner. Both are optional: the forge adapter gives them.
	Milestones    MilestoneLister
	Organizations OrganizationLister

	view atomic.Pointer[catalogView]
}

// catalogView never changes once stored, so readers need no lock.
type catalogView struct {
	repositories  []ForgeRepository           // sorted by full name, without case
	readAt        time.Time                   // last successful read, zero when none
	err           error                       // cause of the last failed read, nil after a success
	milestones    map[string][]ForgeMilestone // full name in lower case -> its milestones, sorted
	organizations map[string]bool             // names in lower case; nil when never read
}

// Refresh reads the list of Lister. On failure the last list stays and the failure is returned.
// ponytail: one caller at a time (the refresh loop of ForgeSync); readers may run concurrently.
func (c *RepositoryCatalog) Refresh(ctx context.Context) error {
	if c.Lister == nil {
		return nil
	}
	repositories, err := c.Lister.Repositories(ctx)
	previous := c.view.Load()
	if err != nil {
		next := &catalogView{err: err}
		if previous != nil {
			next.repositories, next.readAt = previous.repositories, previous.readAt
			next.milestones, next.organizations = previous.milestones, previous.organizations
		}
		c.view.Store(next)
		return &RepositoriesUnavailableError{Err: err}
	}
	sorted := slices.Clone(repositories)
	slices.SortFunc(sorted, func(a, b ForgeRepository) int {
		return cmp.Or(cmp.Compare(strings.ToLower(a.FullName), strings.ToLower(b.FullName)), cmp.Compare(a.FullName, b.FullName))
	})
	var lastMilestones map[string][]ForgeMilestone
	var lastOrganizations map[string]bool
	if previous != nil {
		lastMilestones, lastOrganizations = previous.milestones, previous.organizations
	}
	c.view.Store(&catalogView{
		repositories: sorted, readAt: c.Now(),
		milestones:    c.readMilestones(ctx, sorted, lastMilestones),
		organizations: c.readOrganizations(ctx, lastOrganizations),
	})
	return nil
}

// state tells how current the list is, and when it was read last.
func (c *RepositoryCatalog) state() (RepositoriesState, time.Time) {
	v := c.view.Load()
	if v == nil || v.readAt.IsZero() {
		return RepositoriesUnavailable, time.Time{}
	}
	if v.err != nil || (c.StaleAfter > 0 && c.Now().Sub(v.readAt) > c.StaleAfter) {
		return RepositoriesStale, v.readAt
	}
	return RepositoriesFresh, v.readAt
}

// List gives a page of the repositories that match f.
func (c *RepositoryCatalog) List(f RepositoryFilter) RepositoryList {
	limit, page := f.Limit, max(f.Page, 1)
	if limit <= 0 {
		limit = DefaultRepositoryLimit
	}
	limit = min(limit, MaxRepositoryLimit)
	out := RepositoryList{Repositories: []RepositoryEntry{}, Page: page, Limit: limit, State: RepositoriesUnavailable}
	v := c.view.Load()
	out.State, out.RefreshedAt = c.state()
	if out.State == RepositoriesUnavailable {
		return out
	}
	query := strings.ToLower(f.Query)
	var matching []ForgeRepository
	for _, r := range v.repositories {
		if strings.Contains(strings.ToLower(r.FullName), query) && (f.Owner == "" || strings.EqualFold(r.Owner, f.Owner)) {
			matching = append(matching, r)
		}
	}
	out.Total = len(matching)
	from := min((page-1)*limit, len(matching))
	for _, r := range matching[from:min(from+limit, len(matching))] {
		entry := RepositoryEntry{ForgeRepository: r}
		if c.Directory != nil {
			entry.Project, _ = c.Directory.ProjectOf(r.FullName)
		}
		out.Repositories = append(out.Repositories, entry)
	}
	return out
}
