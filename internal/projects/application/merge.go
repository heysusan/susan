package application

import (
	"context"
	"errors"
	"slices"

	"github.com/gplanchat/susan/internal/projects/domain"
)

// BranchHeadReader is the driven port that reads the head commit of a branch of a project on the forge. found is false for a
// branch the forge does not list.
type BranchHeadReader interface {
	Head(ctx context.Context, project, branch string) (sha string, found bool, err error)
}

// RunView is a run started for an item.
type RunView struct {
	Run OperatorRun
}

const mergeOp = "start a merge"

// StartMerge starts a merge-change run on the branch of the item that waits for a merge (design D6), at the head the forge
// gives for that branch, on the head of the default branch as base, and records the branch, the head, the base and the
// image of the run on its link with a verification_requested event. On a gated project, author must be an acceptor
// (authored is false for a request that names no author). A branch that changes the tooling paths starts no run and
// appends a verification_refused event. A run whose record cannot be written is cancelled.
func (s *Service) StartMerge(ctx context.Context, id domain.ItemID, author string, authored bool) (RunView, error) {
	if s.Runs == nil || s.Links == nil || s.MergeRecords == nil || s.BranchHeads == nil || s.Progress == nil {
		return RunView{}, &NotConfiguredError{Port: "Runs, Links, MergeRecords, BranchHeads and Progress"}
	}
	if s.GateEvents == nil {
		return RunView{}, &NotConfiguredError{Port: "GateEvents"}
	}
	if s.GateReader == nil {
		return RunView{}, &NotConfiguredError{Port: "GateReader"}
	}
	item, found, err := s.Items.Find(ctx, id)
	if err != nil {
		return RunView{}, &StorageError{Op: mergeOp, Err: err}
	}
	if !found {
		return RunView{}, &ItemNotFoundError{ItemID: id}
	}
	gated := s.Gated != nil && s.Gated(item.Project())
	if gated {
		if !authored || author == "" {
			return RunView{}, &AuthorMissingError{}
		}
		// ponytail: "local" is the author of a dashboard without the sign-in of the forge.
		if !(author == "local" && !s.Settings.SSO) && !slices.Contains(s.Settings.Acceptors, author) {
			return RunView{}, &NotAnAcceptorError{}
		}
	}
	if err := s.checkNoActiveRun(ctx, id); err != nil {
		return RunView{}, err
	}
	v, err := s.view(ctx, item)
	if err != nil {
		return RunView{}, err
	}
	branch := mergeBranch(v, gated)
	if branch == "" {
		return RunView{}, &NothingToMergeError{Item: id}
	}
	head, found, err := s.BranchHeads.Head(ctx, item.Project(), branch)
	if err != nil {
		return RunView{}, &ForgeUnavailableError{Err: err}
	}
	if !found {
		return RunView{}, &NothingToMergeError{Item: id}
	}
	_, base, err := s.GateReader.DefaultHead(ctx, item.Project())
	if _, missing := errors.AsType[*DefaultBranchMissingError](err); missing {
		return RunView{}, &NothingToMergeError{Item: id}
	}
	if err != nil {
		return RunView{}, &ForgeUnavailableError{Err: err}
	}
	stream := domain.GateStream(s.projectName(item.Project()), item.Change())
	paths, err := s.GateReader.Tooling(ctx, item.Project(), head, base)
	if err != nil {
		return RunView{}, &ForgeUnavailableError{Err: err}
	}
	if len(paths) > 0 {
		refused := domain.GateEvent{
			Stream: stream, Type: domain.VerificationRefused, At: s.Now(), Branch: branch, Commit: head, Base: base,
			Author: author, Code: "tooling_changed", Paths: paths,
		}
		if err := s.GateEvents.Append(ctx, refused); err != nil {
			return RunView{}, &StorageError{Op: mergeOp, Err: err}
		}
		return RunView{}, &ToolingChangedError{Paths: paths}
	}
	spec := StartSpec{
		Project: item.Project(), Workflow: "merge-change", StackRef: base,
		Inputs: map[string]string{"branch": branch, "expected_head": head, "base": base},
	}
	started, _, err := s.startAndLink(ctx, spec, func(context.Context, domain.RunID) (domain.ItemID, error) { return id, nil })
	if failed, ok := errors.AsType[*StartFailedError](err); ok {
		failed.Item = id
	}
	if err != nil {
		return RunView{}, err
	}
	requested := domain.GateEvent{
		Stream: stream, Type: domain.VerificationRequested, At: s.Now(), Run: string(started.ID), Branch: branch,
		Commit: head, Base: base, Image: started.Image, Author: author,
	}
	if err := s.MergeRecords.BeginMerge(ctx, started.ID, branch, head, base, started.Image, 0, requested); err != nil {
		return RunView{}, &RunNotLinkedError{Item: id, Run: started.ID, Err: errors.Join(err, s.Runs.Cancel(ctx, started.ID))}
	}
	return RunView{Run: started}, nil
}

// projectName is the project of the reference ref for the gate streams: ProjectName of ref, or ref without it.
func (s *Service) projectName(ref string) string {
	if s.ProjectName == nil {
		return ref
	}
	return s.ProjectName(ref)
}

// MergeRunEnd is the end of a merge run as the operator reports it: the run state, the push status and commit, and the
// name of the failed step, "" when no step failed.
type MergeRunEnd struct {
	State, PushStatus, PushCommit, FailedStep string
}

// FinishMerge follows up the end of the merge run run and records its outcome (design D5).
// A failed step decides before the run state. An error of the forge or of the operator, and a MergePendingError,
// record nothing and are returned: the sweep retries.
func (s *Service) FinishMerge(ctx context.Context, run domain.RunID, end MergeRunEnd) error {
	if s.MergeRecords == nil || s.MergeRequests == nil {
		return &NotConfiguredError{Port: "MergeRecords and MergeRequests"}
	}
	const op = "follow up a merge"
	record, found, err := s.MergeRecords.MergeOf(ctx, run)
	if err != nil {
		return &StorageError{Op: op, Err: err}
	}
	if !found || record.Outcome != "" {
		return nil
	}
	outcome, err := s.mergeOutcome(ctx, record, end)
	if err != nil {
		return err
	}
	if _, err := s.MergeRecords.RecordMerge(ctx, run, outcome, domain.GateEvent{}); err != nil {
		return &StorageError{Op: op, Err: err}
	}
	return nil
}

// mergeOutcome is record with the outcome of end, merging the tested commit when the run completed.
func (s *Service) mergeOutcome(ctx context.Context, record MergeRecord, end MergeRunEnd) (MergeRecord, error) {
	switch end.FailedStep {
	case "head":
		record.Outcome = domain.MergeBranchMoved
		return record, nil
	case "merge":
		record.Outcome = domain.MergeConflict
		return record, nil
	case "test":
		record.Outcome = domain.MergeTestsFailed
		return record, nil
	}
	commit := ""
	if end.State == "completed" && end.FailedStep == "" {
		switch end.PushStatus {
		case "pushed":
			commit = end.PushCommit
		case "unchanged":
			commit = record.Head
		}
	}
	if commit == "" {
		record.Outcome = domain.MergeRunFailed
		return record, nil
	}
	item, found, err := s.Items.Find(ctx, record.Item)
	if err != nil {
		return record, &StorageError{Op: "follow up a merge", Err: err}
	}
	if !found {
		return record, &ItemNotFoundError{ItemID: record.Item}
	}
	project := item.Project()
	merged, at, err := s.MergeRequests.State(ctx, project, record.Branch, commit)
	if err != nil {
		return record, err
	}
	if merged {
		record.Outcome, record.Commit = domain.MergeMerged, at
		return record, nil
	}
	number, err := s.MergeRequests.Open(ctx, project, record.Branch)
	if err != nil {
		return record, err
	}
	at, mergeErr := s.MergeRequests.MergeAt(ctx, project, number, commit)
	if mergeErr == nil {
		record.Outcome, record.PullRequest, record.Commit = domain.MergeMerged, number, at
		return record, nil
	}
	refused, isRefused := errors.AsType[*MergeRefusedError](mergeErr)
	_, isMainMoved := errors.AsType[*MainMovedError](mergeErr)
	_, isBranchMoved := errors.AsType[*BranchMovedError](mergeErr)
	if !isRefused && !isMainMoved && !isBranchMoved {
		return record, mergeErr
	}
	// An overlapping pass may have merged first: its merge, not this refusal, is the outcome.
	merged, at, err = s.MergeRequests.State(ctx, project, record.Branch, commit)
	if err != nil {
		return record, err
	}
	switch {
	case merged:
		record.Outcome, record.Commit = domain.MergeMerged, at
	case isMainMoved:
		record.Outcome = domain.MergeMainMoved
	case isBranchMoved:
		record.Outcome = domain.MergeBranchMoved
	default:
		record.Outcome, record.ForgeStatus = domain.MergeForgeRefused, refused.Status
	}
	return record, nil
}

// mergeBranch is the branch of the item that waits for a merge, or "" when none does (design D6): the build branch its
// progress names, or its drafting branch. A backlog item of a gated project merges its drafting branch with acceptance none.
func mergeBranch(v ItemView, gated bool) string {
	p := v.Progress
	if p == nil || !p.Known {
		return ""
	}
	allDone := p.Tasks != nil && p.Tasks.Total > 0 && p.Tasks.Done == p.Tasks.Total
	drafting := "docs/propose-" + v.Item.Change()
	switch {
	case (v.Status == domain.InProgress || v.Status == domain.InReview) && allDone:
		return p.ChangeBranch
	case v.Status == domain.Backlog && p.Accepted == PlaceBranch,
		v.Status == domain.Backlog && gated && p.Accepted == PlaceNone && p.DraftingBranch,
		v.Status == domain.Done && p.Archived == PlaceBranch:
		return drafting
	}
	return ""
}

// lastMerge is the record of the last merge link of linked, or nil when there is none or no MergeRecords.
func (s *Service) lastMerge(ctx context.Context, linked []RunLink) (*MergeRecord, error) {
	if s.MergeRecords == nil {
		return nil, nil
	}
	for i := len(linked) - 1; i >= 0; i-- {
		if linked[i].Kind != domain.MergeRun {
			continue
		}
		r, found, err := s.MergeRecords.MergeOf(ctx, linked[i].Run)
		if err != nil {
			return nil, &StorageError{Op: "read the last merge of an item", Err: err}
		}
		if found {
			return &r, nil
		}
		return nil, nil
	}
	return nil, nil
}
