package application

import (
	"context"
	"errors"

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
// gives for that branch, and records the branch and the head on the link of the run. A run whose record cannot be written
// is cancelled.
func (s *Service) StartMerge(ctx context.Context, id domain.ItemID) (RunView, error) {
	if s.Runs == nil || s.Links == nil || s.MergeRecords == nil || s.BranchHeads == nil || s.Progress == nil {
		return RunView{}, &NotConfiguredError{Port: "Runs, Links, MergeRecords, BranchHeads and Progress"}
	}
	item, found, err := s.Items.Find(ctx, id)
	if err != nil {
		return RunView{}, &StorageError{Op: mergeOp, Err: err}
	}
	if !found {
		return RunView{}, &ItemNotFoundError{ItemID: id}
	}
	if err := s.checkNoActiveRun(ctx, id); err != nil {
		return RunView{}, err
	}
	v, err := s.view(ctx, item)
	if err != nil {
		return RunView{}, err
	}
	branch, head := "", ""
	for _, candidate := range mergeBranches(v) {
		sha, found, err := s.BranchHeads.Head(ctx, item.Project(), candidate)
		if err != nil {
			return RunView{}, &ForgeUnavailableError{Err: err}
		}
		if found {
			branch, head = candidate, sha
			break
		}
	}
	if branch == "" {
		return RunView{}, &NothingToMergeError{Item: id}
	}
	spec := StartSpec{Project: item.Project(), Workflow: "merge-change", Inputs: map[string]string{"branch": branch, "expected_head": head}}
	started, _, err := s.startAndLink(ctx, spec, func(context.Context, domain.RunID) (domain.ItemID, error) { return id, nil })
	if failed, ok := errors.AsType[*StartFailedError](err); ok {
		failed.Item = id
	}
	if err != nil {
		return RunView{}, err
	}
	if err := s.MergeRecords.BeginMerge(ctx, started.ID, branch, head, "", "", 0, domain.GateEvent{}); err != nil {
		return RunView{}, &RunNotLinkedError{Item: id, Run: started.ID, Err: errors.Join(err, s.Runs.Cancel(ctx, started.ID))}
	}
	return RunView{Run: started}, nil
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

// mergeBranches lists the candidate branches of the item that waits for a merge, in order, or nil when none does (design
// D6): the build branches of its change (domain.ChangeBranches), or its drafting branch.
func mergeBranches(v ItemView) []string {
	p := v.Progress
	if p == nil || !p.Known {
		return nil
	}
	allDone := p.Tasks != nil && p.Tasks.Total > 0 && p.Tasks.Done == p.Tasks.Total
	change := v.Item.Change()
	switch {
	case (v.Status == domain.InProgress || v.Status == domain.InReview) && allDone:
		return domain.ChangeBranches(change)
	case v.Status == domain.Backlog && p.Accepted == PlaceBranch, v.Status == domain.Done && p.Archived == PlaceBranch:
		return []string{"docs/propose-" + change}
	}
	return nil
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
