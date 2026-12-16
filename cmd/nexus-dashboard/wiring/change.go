package wiring

import (
	"context"
	"errors"
	"log/slog"
	"regexp"
	"sync"
	"time"

	projapp "github.com/gplanchat/susan/internal/projects/application"
	projdomain "github.com/gplanchat/susan/internal/projects/domain"
	runsapp "github.com/gplanchat/susan/internal/runs/application"
	runsdomain "github.com/gplanchat/susan/internal/runs/domain"
)

// ChangeFiles is what the change reader needs of the forge: the stack reader's heads and files, the entries of a directory
// and the web address of a branch.
type ChangeFiles interface {
	FileSource
	Entries(ctx context.Context, repository, ref, dir string) ([]string, bool, error)
	BranchURL(repository, branch string) string
}

type cachedProgress struct {
	value projapp.ChangeProgress
	at    time.Time
	final bool
}

// ChangeReader reads the progress of a change on the forge and keeps it (design D3 of dashboard-change-board).
type ChangeReader struct {
	Files     ChangeFiles
	Directory interface {
		Repository(project string) (string, bool)
	}
	Branch string
	// Gated says whether a project merges through the gate: its progress then ignores acceptance.yaml; nil gates none.
	Gated func(project string) bool
	TTL   time.Duration
	Now   func() time.Time

	mu          sync.Mutex
	cache       map[string]cachedProgress
	generations map[string]uint64
}

var _ projapp.ChangeProgressReader = (*ChangeReader)(nil)

// numberedTask matches a numbered task line of a tasks.md: slices (1.1.1) and criteria (D1) do not match.
var numberedTask = regexp.MustCompile(`(?m)^- \[([ xX])\] [0-9]+\.[0-9]+ `)

const archiveFolder = "openspec/changes/archive"

// Progress reads the progress of a change, or returns the one kept for it.
// ponytail: 3 to 13 forge calls per change on a cold cache; past a few dozen changes, read the branches once per repository.
func (r *ChangeReader) Progress(ctx context.Context, project, change string) (projapp.ChangeProgress, error) {
	repository, ok := r.repository(project)
	if !ok {
		if d, loads := r.Directory.(interface{ Loaded() bool }); loads && !d.Loaded() {
			// Before the first read of the projects (a restart), no project is listed yet: not untracked, unknown for now.
			return projapp.ChangeProgress{Known: false, Reason: projapp.ForgeUnavailable}, nil
		}
		return projapp.ChangeProgress{Known: false, Reason: projapp.UntrackedProject}, nil
	}
	key := repository + "\x00" + change
	r.mu.Lock()
	entry, ok := r.cache[key]
	generation := r.generations[key]
	r.mu.Unlock()
	if ok && (entry.final || r.Now().Sub(entry.at) < r.TTL) {
		return entry.value, nil
	}
	at := r.Now()
	progress, err := r.read(ctx, repository, change, r.Gated != nil && r.Gated(project))
	if err != nil {
		return projapp.ChangeProgress{}, &ChangeProgressError{Repository: repository, Change: change, Err: err}
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.generations[key] == generation {
		if r.cache == nil {
			r.cache = map[string]cachedProgress{}
		}
		r.cache[key] = cachedProgress{value: progress, at: at, final: progress.Archived == projapp.PlaceMain}
	}
	return progress, nil
}

func (r *ChangeReader) read(ctx context.Context, repository, change string, gated bool) (projapp.ChangeProgress, error) {
	mainBranch := r.mainBranch()
	draftingBranch, changeBranches := "docs/propose-"+change, projdomain.ChangeBranches(change)
	// The forge answers each call in up to a few seconds: the heads are read together, then the four lookups below run
	// together, each trying its branches in order. One after the other, the 3 to 13 calls missed the deadline of the progress.
	branches := append([]string{mainBranch, draftingBranch}, changeBranches...)
	shas := make([]string, len(branches))
	found := make([]bool, len(branches))
	reads := make([]func() error, len(branches))
	for i, branch := range branches {
		reads[i] = func() (err error) {
			shas[i], found[i], err = r.Files.Commit(ctx, repository, branch)
			return err
		}
	}
	if err := concurrently(reads...); err != nil {
		return projapp.ChangeProgress{}, err
	}
	heads := map[string]string{}
	for i, branch := range branches {
		if found[i] {
			heads[branch] = shas[i]
		}
	}
	progress := projapp.ChangeProgress{Known: true, Accepted: projapp.PlaceNone, Archived: projapp.PlaceNone}
	_, progress.DraftingBranch = heads[draftingBranch]
	if progress.DraftingBranch {
		progress.DraftingBranchURL = r.Files.BranchURL(repository, draftingBranch)
	}
	for _, branch := range changeBranches {
		if _, ok := heads[branch]; ok {
			progress.ChangeBranch = branch
			progress.ChangeBranchURL = r.Files.BranchURL(repository, branch)
			break
		}
	}
	places := []struct {
		branch string
		place  projapp.Place
	}{{mainBranch, projapp.PlaceMain}, {draftingBranch, projapp.PlaceBranch}}

	dir := "openspec/changes/" + change + "/"
	archived := regexp.MustCompile(`^[0-9]{4}-[0-9]{2}-[0-9]{2}-` + regexp.QuoteMeta(change) + `$`)
	accepted := func() error {
		if gated {
			// A gated project has no acceptance.yaml: the proposal reaching the default branch accepts the change.
			sha, ok := heads[mainBranch]
			if !ok {
				return nil
			}
			_, found, err := r.Files.File(ctx, repository, sha, dir+"proposal.md")
			if found {
				progress.Accepted = projapp.PlaceMain
			}
			return err
		}
		for _, p := range places {
			sha, ok := heads[p.branch]
			if !ok {
				continue
			}
			_, found, err := r.Files.File(ctx, repository, sha, dir+"acceptance.yaml")
			if err != nil {
				return err
			}
			if found {
				progress.Accepted = p.place
				return nil
			}
		}
		return nil
	}
	archive := func() error {
		for _, p := range places {
			sha, ok := heads[p.branch]
			if !ok {
				continue
			}
			names, _, err := r.Files.Entries(ctx, repository, sha, archiveFolder)
			if err != nil {
				return err
			}
			for _, name := range names {
				if archived.MatchString(name) {
					progress.Archived = p.place
					return nil
				}
			}
		}
		return nil
	}
	tasks := func() error {
		for _, branch := range []string{progress.ChangeBranch, mainBranch, draftingBranch} {
			sha, ok := heads[branch]
			if !ok {
				continue
			}
			content, found, err := r.Files.File(ctx, repository, sha, dir+"tasks.md")
			if err != nil {
				return err
			}
			if found {
				progress.Tasks = countTasks(string(content))
				return nil
			}
		}
		return nil
	}
	review := func() error {
		record, found, err := r.reviewAt(ctx, repository, change, heads, []string{draftingBranch, mainBranch})
		var invalid *projdomain.InvalidReviewRecordError
		switch {
		case errors.As(err, &invalid):
			// A corrupt record leaves Review nil; the other fields still read.
			slog.Warn("egm-review.json is not a review record", "repository", repository, "change", change, "err", err)
			return nil
		case err != nil:
			return err
		case found:
			counts := record.Counts()
			progress.Review = &counts
			progress.ReviewStatus = record.Status
		}
		return nil
	}
	// Each lookup writes its own field of progress.
	if err := concurrently(accepted, archive, tasks, review); err != nil {
		return projapp.ChangeProgress{}, err
	}
	return progress, nil
}

// mainBranch is the branch the dashboard validates on, main by default.
func (r *ChangeReader) mainBranch() string {
	if r.Branch == "" {
		return "main"
	}
	return r.Branch
}

// concurrently runs the reads together and returns the first error, once all of them are over.
func concurrently(reads ...func() error) error {
	errs := make([]error, len(reads))
	var wg sync.WaitGroup
	for i, read := range reads {
		wg.Add(1)
		go func() {
			defer wg.Done()
			errs[i] = read()
		}()
	}
	wg.Wait()
	for _, err := range errs {
		if err != nil {
			return err
		}
	}
	return nil
}

func countTasks(content string) *projapp.TaskCount {
	count := &projapp.TaskCount{}
	for _, match := range numberedTask.FindAllStringSubmatch(content, -1) {
		count.Total++
		if match[1] != " " {
			count.Done++
		}
	}
	return count
}

// Retain drops the kept progress of every change outside keep.
func (r *ChangeReader) Retain(keep []projapp.ChangeRef) {
	kept := map[string]bool{}
	for _, ref := range keep {
		if repository, ok := r.repository(ref.Project); ok {
			kept[repository+"\x00"+ref.Change] = true
		}
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	for key := range r.cache {
		if !kept[key] {
			r.drop(key)
		}
	}
}

// Forget drops the kept progress of one change, so that the next read reaches the forge.
func (r *ChangeReader) Forget(project, change string) {
	repository, ok := r.repository(project)
	if !ok {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.drop(repository + "\x00" + change)
}

// drop deletes an entry and raises its generation, so that a read begun before does not store its result. r.mu is held.
func (r *ChangeReader) drop(key string) {
	delete(r.cache, key)
	if r.generations == nil {
		r.generations = map[string]uint64{}
	}
	r.generations[key]++
}

// ChangeProgressError means the progress of a change could not be read on the forge; Err says why.
type ChangeProgressError struct {
	Repository, Change string
	Err                error
}

func (*ChangeProgressError) Error() string {
	return "The progress of the change could not be read on the forge."
}
func (e *ChangeProgressError) Unwrap() error { return e.Err }

// ProgressEviction drops the kept progress of the change of a finished run, then passes the events on (design D3).
type ProgressEviction struct {
	Next     runsapp.EventPublisher
	Runs     projapp.RunItems
	Items    projapp.ItemRepository
	Progress *ChangeReader
	Log      *slog.Logger
}

var _ runsapp.EventPublisher = ProgressEviction{}

// Publish forgets the progress of the change of each finished run, then passes the batch on. A failed lookup is logged and
// leaves the progress kept until its TTL: the batch still goes on.
func (e ProgressEviction) Publish(ctx context.Context, events []runsdomain.Event) error {
	for _, event := range events {
		if finished, ok := event.(runsdomain.RunFinished); ok {
			e.forget(ctx, projdomain.RunID(finished.RunID))
		}
	}
	return e.Next.Publish(ctx, events)
}

func (e ProgressEviction) forget(ctx context.Context, run projdomain.RunID) {
	id, found, err := e.Runs.ItemOf(ctx, run)
	if err != nil {
		e.Log.Warn("the item of a finished run could not be read; its change progress stays kept until it expires", "run", run, "error", err)
		return
	}
	if !found {
		return
	}
	item, found, err := e.Items.Find(ctx, id)
	if err != nil {
		e.Log.Warn("the item of a finished run could not be read; its change progress stays kept until it expires", "run", run, "item", id, "error", err)
		return
	}
	if found && item.Change() != "" {
		e.Progress.Forget(item.Project(), item.Change())
	}
}

// repository gives the repository of a project on the cluster forge: the one of a registered project, or the owner/repo itself
// for a repository that no cluster project holds yet. False for a project unlisted, without repository, or on an external forge.
func (r *ChangeReader) repository(project string) (string, bool) {
	repository, ok := r.Directory.Repository(project)
	if !ok && projapp.IsRepositoryName(project) {
		repository, ok = project, true
	}
	if !ok || repository == "" || projdomain.IsExternalRepository(repository) {
		return "", false
	}
	return repository, true
}
