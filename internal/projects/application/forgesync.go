package application

import (
	"context"
	"errors"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/gplanchat/susan/internal/projects/domain"
)

// ForgeSync keeps the last known state of the pull requests of the followed repositories. Webhooks update it as they arrive; a
// full read of the open pull requests, at startup and at interval, catches up what a lost webhook missed. When the forge does not
// answer, the last known state stays, and Freshness says how old it is: no status is deduced from a failed read.
type ForgeSync struct {
	Forge      Forge
	Directory  *ProjectDirectory  // the projects of the operator and their repositories; nil follows nothing
	Catalog    *RepositoryCatalog // every repository of the forge, read again at each refresh; nil reads none
	Now        func() time.Time
	StaleAfter time.Duration // age past which a repository counts as stale even without an error; 0 means only an error does
	Log        *slog.Logger

	mu       sync.Mutex
	prs      map[prKey]PullRequest
	reads    map[string]repoRead
	branches map[string]repoBranches // repository -> its build branches, when the forge is a BranchReader
}

// repoBranches is the default branch of a repository and what is known of each of its build branches.
type repoBranches struct {
	main  string
	known map[string]branchState
}

// branchState is a build branch compared with the default branch, at the heads both had then. seenAhead stays true once the
// branch was seen with commits of its own: a branch at the head of the default branch is then a fast-forward merge rather
// than a new branch.
type branchState struct {
	head, mainHead string
	ahead          int
	seenAhead      bool
}

// merged says whether the default branch holds the branch: no commit of its own, and either the default branch moved past it
// or the branch had commits of its own before. A new branch at the head of the default branch is not merged.
// ponytail: an empty branch pushed by hand and left behind while main moves on counts as merged; no run pushes one.
func (b branchState) merged() bool {
	return b.ahead == 0 && (b.head != b.mainHead || b.seenAhead)
}

// BranchFact is what the sync knows of a build branch: the default branch of its repository, how many commits it has that
// the default branch does not hold, and whether the default branch holds it.
type BranchFact struct {
	Default string
	Ahead   int
	Merged  bool
}

type prKey struct {
	repository string
	number     int
}

type repoRead struct {
	lastOK time.Time
	err    error
}

// Freshness tells how current the state of a repository is. ReadAt is zero when it was never read.
type Freshness struct {
	ReadAt time.Time
	Age    time.Duration
	Stale  bool  // the last read failed, or the state is older than StaleAfter, or it was never read
	Err    error // the cause of the last failed read, nil otherwise
}

func (s *ForgeSync) logger() *slog.Logger {
	if s.Log == nil {
		return slog.Default()
	}
	return s.Log
}

// HandleWebhook applies an authentic delivery. A bad signature returns InvalidWebhookError and changes nothing. A delivery
// that carries a pull request updates it (a pull request webhook does not carry the checks, so the known ones stay); a
// delivery that only says the checks changed makes the repository be read again.
func (s *ForgeSync) HandleWebhook(ctx context.Context, w Webhook) error {
	notice, ok, err := s.Forge.Decode(w)
	if err != nil || !ok {
		return err
	}
	if notice.PullRequest == nil {
		if notice.Repository == "" {
			return s.RefreshAll(ctx) // the delivery did not name its repository: read them all
		}
		return s.Refresh(ctx, notice.Repository)
	}
	pr := *notice.PullRequest
	s.mu.Lock()
	defer s.mu.Unlock()
	key := prKey{pr.Repository, pr.Number}
	if pr.CI == CIUnknown {
		pr.CI = CIPending
		if known, found := s.prs[key]; found {
			pr.CI = known.CI
		}
	}
	s.store(pr)
	return nil
}

// Refresh reads the open pull requests of a repository, and the pull requests it knew as open that are no longer listed
// (merged or closed in the meantime). A failure leaves every known state as it was and is recorded for Freshness.
func (s *ForgeSync) Refresh(ctx context.Context, repository string) error {
	open, err := s.Forge.OpenPullRequests(ctx, repository)
	if err != nil {
		return s.failed(repository, err)
	}
	listed := map[int]bool{}
	for _, pr := range open {
		listed[pr.Number] = true
	}
	var gone []int
	s.mu.Lock()
	for key, known := range s.prs {
		if key.repository == repository && known.Open && !listed[key.number] {
			gone = append(gone, key.number)
		}
	}
	s.mu.Unlock()
	resolved := make([]PullRequest, 0, len(gone))
	for _, n := range gone {
		pr, err := s.Forge.PullRequest(ctx, repository, n)
		if err != nil {
			return s.failed(repository, err)
		}
		resolved = append(resolved, pr)
	}
	s.mu.Lock()
	for _, pr := range append(open, resolved...) {
		s.store(pr)
	}
	if s.reads == nil {
		s.reads = map[string]repoRead{}
	}
	s.reads[repository] = repoRead{lastOK: s.Now()}
	s.mu.Unlock()
	if err := s.refreshBranches(ctx, repository); err != nil {
		// The pull requests are read: the branches keep their last known state until the next read.
		s.logger().Warn("branches of the forge not read", "repository", repository, "error", err)
	}
	return nil
}

// refreshBranches compares each build branch of a repository with its default branch, again only when one of their heads
// moved. A branch gone from the forge is forgotten unless it was merged. Nothing happens when the forge does not read branches.
// ponytail: merged branches deleted since are kept for the life of the process; drop them by age if repositories pile them up.
func (s *ForgeSync) refreshBranches(ctx context.Context, repository string) error {
	reader, ok := s.Forge.(BranchReader)
	if !ok {
		return nil
	}
	heads, err := reader.Branches(ctx, repository)
	if err != nil {
		return err
	}
	key := strings.ToLower(repository)
	s.mu.Lock()
	before := s.branches[key]
	s.mu.Unlock()
	mainHead := heads.Heads[heads.Default]
	next := repoBranches{main: heads.Default, known: map[string]branchState{}}
	var failures []error
	for branch, head := range heads.Heads {
		if branch == heads.Default || !domain.IsChangeBranch(branch) {
			continue
		}
		state, known := before.known[branch]
		if !known || state.head != head || state.mainHead != mainHead {
			ahead, err := reader.Ahead(ctx, repository, heads.Default, branch)
			if err != nil {
				// One branch the forge cannot compare (unrelated history, timeout) keeps its last state, or stays unknown,
				// without hiding the other branches of the repository.
				failures = append(failures, &BranchCompareError{Repository: repository, Branch: branch, Err: err})
				if known {
					next.known[branch] = state
				}
				continue
			}
			state = branchState{head: head, mainHead: mainHead, ahead: ahead, seenAhead: state.seenAhead}
		}
		state.seenAhead = state.seenAhead || state.ahead > 0
		next.known[branch] = state
	}
	for branch, state := range before.known {
		if _, listed := heads.Heads[branch]; !listed && state.merged() {
			next.known[branch] = state // deleted once merged: the item stays done, as a merged pull request does
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.branches == nil {
		s.branches = map[string]repoBranches{}
	}
	s.branches[key] = next
	return errors.Join(failures...)
}

// BranchCompareError means the forge did not compare a build branch with the default branch of its repository.
type BranchCompareError struct {
	Repository, Branch string
	Err                error
}

func (*BranchCompareError) Error() string {
	return "The forge did not compare a build branch with the default branch."
}
func (e *BranchCompareError) Unwrap() error { return e.Err }

// Branch returns what is known of a build branch of a repository; false when the branch was not seen on the forge.
func (s *ForgeSync) Branch(repository, branch string) (BranchFact, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	repo, ok := s.branches[strings.ToLower(repository)]
	if !ok {
		return BranchFact{}, false
	}
	state, ok := repo.known[branch]
	if !ok {
		return BranchFact{}, false
	}
	return BranchFact{Default: repo.main, Ahead: state.ahead, Merged: state.merged()}, true
}

func (s *ForgeSync) failed(repository string, err error) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.reads == nil {
		s.reads = map[string]repoRead{}
	}
	read := s.reads[repository]
	read.err = err
	s.reads[repository] = read
	return &ForgeUnavailableError{Repository: repository, Err: err}
}

// store must be called with the lock held.
func (s *ForgeSync) store(pr PullRequest) {
	if s.prs == nil {
		s.prs = map[prKey]PullRequest{}
	}
	if s.reads == nil {
		s.reads = map[string]repoRead{}
	}
	s.prs[prKey{pr.Repository, pr.Number}] = pr
}

// RefreshAll reads the list of the projects again, then every followed repository, then the list of every repository of the
// forge, and joins the failures of the forge. When the list of the projects cannot be read, the last list read is followed (none
// before the first success); Directory logs the failure.
func (s *ForgeSync) RefreshAll(ctx context.Context) error {
	var failures []error
	if s.Directory != nil {
		failures = s.refreshFollowed(ctx)
	}
	if s.Catalog != nil {
		if err := s.Catalog.Refresh(ctx); err != nil {
			s.logger().Warn("repositories of the forge not read", "error", err)
			failures = append(failures, err)
		}
	}
	return errors.Join(failures...)
}

func (s *ForgeSync) refreshFollowed(ctx context.Context) []error {
	_ = s.Directory.Refresh(ctx) // logged by Directory; the last list read stays
	var failures []error
	for _, repo := range s.Directory.ForgeRepositories() {
		if err := s.Refresh(ctx, repo); err != nil {
			s.logger().Warn("forge not read", "repository", repo, "error", err)
			failures = append(failures, err)
		}
	}
	return failures
}

// Run reads every followed repository at once, then at each tick, until the context ends.
func (s *ForgeSync) Run(ctx context.Context, ticks <-chan time.Time) {
	_ = s.RefreshAll(ctx) // failures are logged and kept for Freshness
	for {
		select {
		case <-ticks:
			_ = s.RefreshAll(ctx)
		case <-ctx.Done():
			return
		}
	}
}

// ByBranch returns the pull request of a branch of a repository, an open one first. An empty repository matches the
// branch in every repository, for an item whose repository is unknown.
func (s *ForgeSync) ByBranch(repository, branch string) (PullRequest, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var found PullRequest
	ok := false
	for _, pr := range s.prs {
		if pr.Branch != branch || (repository != "" && !strings.EqualFold(pr.Repository, repository)) {
			continue
		}
		if !ok || (pr.Open && !found.Open) || (pr.Open == found.Open && pr.Number > found.Number) {
			found, ok = pr, true
		}
	}
	return found, ok
}

// OpenPullRequest returns the open pull request of a branch of a repository.
func (s *ForgeSync) OpenPullRequest(repository, branch string) (PullRequest, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, pr := range s.prs {
		if strings.EqualFold(pr.Repository, repository) && pr.Branch == branch && pr.Open {
			return pr, true
		}
	}
	return PullRequest{}, false
}

// Freshness tells how current the state of a repository is.
func (s *ForgeSync) Freshness(repository string) Freshness {
	s.mu.Lock()
	defer s.mu.Unlock()
	read, ok := s.reads[repository]
	f := Freshness{ReadAt: read.lastOK, Err: read.err}
	if !ok || read.lastOK.IsZero() {
		f.Stale = true
		return f
	}
	f.Age = s.Now().Sub(read.lastOK)
	f.Stale = read.err != nil || (s.StaleAfter > 0 && f.Age > s.StaleAfter)
	return f
}

// ForgeFacts is the FactSource that gives the pull request facts of an item, by the branch of the item, and the merge of its
// build branch without a pull request.
type ForgeFacts struct {
	Sync *ForgeSync
	// Branch is the branch an item is worked on; nil means the build branches of its change (domain.ChangeBranches:
	// <type>/<name> or feat/<change>, then change/<change>), then <change>.
	Branch func(*domain.Item) string
	// Gated says whether a project merges through the gate: its pull requests then play no part in its status; nil gates none.
	Gated func(project string) bool
}

// BuildBranch is the build branch of an item on the forge: its name, the default branch of its repository, how many commits
// it has that the default branch does not hold, and the number of its open pull request, 0 when none is open.
type BuildBranch struct {
	Name, DefaultBranch string
	Ahead               int
	PullRequest         int
}

func (f ForgeFacts) branches(item *domain.Item) []string {
	if f.Branch != nil {
		return []string{f.Branch(item)}
	}
	return append(domain.ChangeBranches(item.Change()), item.Change())
}

func (f ForgeFacts) Facts(_ context.Context, item *domain.Item) (domain.Evidence, error) {
	branches := f.branches(item)
	if branches[len(branches)-1] == "" {
		return domain.Evidence{}, nil
	}
	repository, known := f.repository(item)
	if !known {
		repository = ""
	}
	var e domain.Evidence
	for _, b := range branches {
		if f.Gated != nil && f.Gated(item.Project()) {
			break
		}
		if pr, ok := f.Sync.ByBranch(repository, b); ok {
			e.PROpen, e.PRMerged = pr.Open, pr.Merged
			break
		}
	}
	if !e.PRMerged {
		if fact, _, _, ok := f.branchFact(item); ok {
			e.BranchMerged = fact.Merged
		}
	}
	return e, nil
}

// BuildBranch returns the first build branch of an item that the forge holds; false when it holds none or the item has no
// repository on the cluster forge.
func (f ForgeFacts) BuildBranch(item *domain.Item) (BuildBranch, bool) {
	fact, name, repository, ok := f.branchFact(item)
	if !ok {
		return BuildBranch{}, false
	}
	out := BuildBranch{Name: name, DefaultBranch: fact.Default, Ahead: fact.Ahead}
	if pr, found := f.Sync.OpenPullRequest(repository, name); found {
		out.PullRequest = pr.Number
	}
	return out, true
}

func (f ForgeFacts) branchFact(item *domain.Item) (fact BranchFact, branch, repository string, ok bool) {
	repository, ok = f.repository(item)
	if !ok {
		return BranchFact{}, "", "", false
	}
	for _, b := range f.branches(item) {
		if fact, found := f.Sync.Branch(repository, b); found {
			return fact, b, repository, true
		}
	}
	return BranchFact{}, "", "", false
}

// repository is the repository of the item on the cluster forge: the one of its registered project, or the project itself
// when it is an "owner/name".
func (f ForgeFacts) repository(item *domain.Item) (string, bool) {
	if f.Sync.Directory != nil {
		if repository, ok := f.Sync.Directory.Repository(item.Project()); ok && repository != "" {
			return repository, true
		}
	}
	return item.Project(), IsRepositoryName(item.Project())
}

// CombineFacts merges the facts of several sources: a fact holds when any source says so.
type CombineFacts []FactSource

func (c CombineFacts) Facts(ctx context.Context, item *domain.Item) (domain.Evidence, error) {
	var out domain.Evidence
	for _, source := range c {
		e, err := source.Facts(ctx, item)
		if err != nil {
			return domain.Evidence{}, err
		}
		out.Confirmed = out.Confirmed || e.Confirmed
		out.Started = out.Started || e.Started
		out.PROpen = out.PROpen || e.PROpen
		out.PRMerged = out.PRMerged || e.PRMerged
		out.BranchMerged = out.BranchMerged || e.BranchMerged
		out.Closed = out.Closed || e.Closed
		out.StoppedForBudget = out.StoppedForBudget || e.StoppedForBudget
	}
	return out, nil
}
