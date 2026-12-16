package application

import (
	"context"
	"errors"
	"slices"
	"strings"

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
	gated := s.gated(item.Project())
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
	started, err := s.beginVerification(ctx, item, branch, head, author, "", 0)
	if err != nil {
		return RunView{}, err
	}
	return RunView{Run: started}, nil
}

// beginVerification starts a merge-change run of item on branch at head, on the head of the default branch as base, and
// records the branch, the head, the base, the image and attempt on its link with a verification_requested event that
// carries author and code. A branch that changes the tooling paths starts no run, appends a verification_refused event and
// gives a ToolingChangedError. A run whose record cannot be written is cancelled.
func (s *Service) beginVerification(ctx context.Context, item *domain.Item, branch, head, author, code string, attempt int) (OperatorRun, error) {
	id := item.ID()
	_, base, err := s.GateReader.DefaultHead(ctx, item.Project())
	if _, missing := errors.AsType[*DefaultBranchMissingError](err); missing {
		return OperatorRun{}, &NothingToMergeError{Item: id}
	}
	if err != nil {
		return OperatorRun{}, &ForgeUnavailableError{Err: err}
	}
	stream := s.gateStream(item)
	paths, err := s.GateReader.Tooling(ctx, item.Project(), head, base)
	if err != nil {
		return OperatorRun{}, &ForgeUnavailableError{Err: err}
	}
	if len(paths) > 0 {
		refused := domain.GateEvent{
			Stream: stream, Type: domain.VerificationRefused, At: s.Now(), Branch: branch, Commit: head, Base: base,
			Author: author, Code: "tooling_changed", Paths: paths,
		}
		if err := s.GateEvents.Append(ctx, refused); err != nil {
			return OperatorRun{}, &StorageError{Op: mergeOp, Err: err}
		}
		return OperatorRun{}, &ToolingChangedError{Paths: paths}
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
		return OperatorRun{}, err
	}
	requested := domain.GateEvent{
		Stream: stream, Type: domain.VerificationRequested, At: s.Now(), Run: string(started.ID), Branch: branch,
		Commit: head, Base: base, Image: started.Image, Author: author, Code: code,
	}
	if err := s.MergeRecords.BeginMerge(ctx, started.ID, branch, head, base, started.Image, attempt, requested); err != nil {
		return OperatorRun{}, &RunNotLinkedError{Item: id, Run: started.ID, Err: errors.Join(err, s.Runs.Cancel(ctx, started.ID))}
	}
	return started, nil
}

// startVerification verifies again, with no author, the commit verified of branch after main moved, at the attempt
// attempt (design D1). A branch whose head on the forge is not verified, or that the forge does not list, appends a
// verification_refused event with the code branch_moved and starts no run; a guard refusal of beginVerification starts no
// run either. Both give nil.
func (s *Service) startVerification(ctx context.Context, id domain.ItemID, branch, verified string, attempt int) error {
	item, found, err := s.Items.Find(ctx, id)
	if err != nil {
		return &StorageError{Op: mergeOp, Err: err}
	}
	if !found {
		return &ItemNotFoundError{ItemID: id}
	}
	head, found, err := s.GateReader.Head(ctx, item.Project(), branch)
	if err != nil {
		return &ForgeUnavailableError{Err: err}
	}
	if !found || head != verified {
		refused := domain.GateEvent{
			Stream: s.gateStream(item), Type: domain.VerificationRefused, At: s.Now(), Branch: branch, Commit: verified,
			Code: "branch_moved",
		}
		if err := s.GateEvents.Append(ctx, refused); err != nil {
			return &StorageError{Op: mergeOp, Err: err}
		}
		return nil
	}
	_, err = s.beginVerification(ctx, item, branch, verified, "", "main_moved", attempt)
	if _, refused := errors.AsType[*ToolingChangedError](err); refused {
		return nil
	}
	return err
}

// gateStream is the stream of the gate events of item.
func (s *Service) gateStream(item *domain.Item) string {
	return domain.GateStream(s.projectName(item.Project()), item.Change())
}

// projectName is the project of the reference ref for the gate streams: ProjectName of ref, or ref without it.
func (s *Service) projectName(ref string) string {
	if s.ProjectName == nil {
		return ref
	}
	return s.ProjectName(ref)
}

// MergeRunEnd is the end of a merge run as the operator reports it: the run state, the push status and commit, and the
// name of the failed step, "" when no step failed. PushMessage is the message of the push report.
type MergeRunEnd struct {
	State, PushStatus, PushCommit, FailedStep string
	PushMessage                               string
}

// FinishMerge follows up the end of the merge run run (design D1 and D4). A run that pushed or left unchanged the commit
// that the forge reads at the head of its branch records verified, then advances; any other end records its outcome with
// a verification_failed event. A link already verified advances with no new check.
func (s *Service) FinishMerge(ctx context.Context, run domain.RunID, end MergeRunEnd) error {
	if s.MergeRecords == nil || s.MergeRequests == nil {
		return &NotConfiguredError{Port: "MergeRecords and MergeRequests"}
	}
	if s.GateEvents == nil {
		return &NotConfiguredError{Port: "GateEvents"}
	}
	if s.GateReader == nil {
		return &NotConfiguredError{Port: "GateReader"}
	}
	record, found, err := s.MergeRecords.MergeOf(ctx, run)
	if err != nil {
		return &StorageError{Op: followOp, Err: err}
	}
	if !found || (record.Outcome != "" && record.Outcome != domain.MergeVerified) {
		return nil
	}
	record.Run = run
	item, found, err := s.Items.Find(ctx, record.Item)
	if err != nil {
		return &StorageError{Op: followOp, Err: err}
	}
	if !found {
		return &ItemNotFoundError{ItemID: record.Item}
	}
	if record.Outcome == domain.MergeVerified {
		return s.advance(ctx, item, record)
	}
	outcome, cause, err := s.verify(ctx, item, record, end)
	if err != nil {
		return err
	}
	if outcome != domain.MergeVerified {
		record.Outcome = outcome
		e := s.mergeEvent(item, record, domain.VerificationFailed)
		e.Cause = cause
		_, err := s.recordMerge(ctx, record, e)
		return err
	}
	record.Outcome, record.Commit = domain.MergeVerified, end.PushCommit
	recorded, err := s.recordMerge(ctx, record, s.mergeEvent(item, record, domain.VerificationPassed))
	if err != nil || !recorded {
		return err
	}
	return s.advance(ctx, item, record)
}

const followOp = "follow up a merge"

// verify is the outcome of the end of the run of record, with the cause of a failed verification: verified when the run
// pushed or left unchanged the commit that the forge reads at the head of its branch.
func (s *Service) verify(ctx context.Context, item *domain.Item, record MergeRecord, end MergeRunEnd) (domain.MergeOutcome, string, error) {
	if record.Base == "" {
		return domain.MergeRunFailed, "", nil
	}
	switch end.FailedStep {
	case "head":
		return domain.MergeBranchMoved, end.FailedStep, nil
	case "merge":
		return domain.MergeConflict, end.FailedStep, nil
	case "test":
		return domain.MergeTestsFailed, end.FailedStep, nil
	}
	if end.PushStatus != "pushed" && end.PushStatus != "unchanged" {
		if end.PushStatus == "failed" && strings.HasPrefix(end.PushMessage, "tree_mismatch:") {
			return domain.MergeRunFailed, "tree_mismatch", nil
		}
		return domain.MergeRunFailed, end.PushStatus, nil
	}
	if end.State != "completed" {
		return domain.MergeRunFailed, "", nil
	}
	head, found, err := s.GateReader.Head(ctx, item.Project(), record.Branch)
	if err != nil {
		return "", "", &ForgeUnavailableError{Err: err}
	}
	if !found || head != end.PushCommit {
		return domain.MergeRunFailed, "branch_head", nil
	}
	return domain.MergeVerified, "", nil
}

// advance merges the commit verified of record into the default branch (design D4). A main that moved records main_moved
// and verifies again, 3 times at most. An error that leaves the merge open (forge or operator unreachable, merge pending,
// gate not configured) records nothing, leaves verified, and is returned.
func (s *Service) advance(ctx context.Context, item *domain.Item, record MergeRecord) error {
	project, commit := item.Project(), record.Commit
	merged, at, err := s.MergeRequests.State(ctx, project, record.Branch, commit)
	if err != nil {
		return err
	}
	if merged {
		record.Outcome, record.Commit = domain.MergeMerged, at
		_, err := s.recordMerge(ctx, record, s.mergeEvent(item, record, domain.MainAdvanced))
		return err
	}
	number, err := s.MergeRequests.Open(ctx, project, record.Branch)
	if err != nil {
		return err
	}
	at, mergeErr := s.MergeRequests.MergeAt(ctx, project, number, commit)
	if mergeErr == nil {
		record.Outcome, record.PullRequest, record.Commit = domain.MergeMerged, number, at
		_, err := s.recordMerge(ctx, record, s.mergeEvent(item, record, domain.MainAdvanced))
		return err
	}
	refused, isRefused := errors.AsType[*MergeRefusedError](mergeErr)
	_, isMainMoved := errors.AsType[*MainMovedError](mergeErr)
	_, isBranchMoved := errors.AsType[*BranchMovedError](mergeErr)
	if !isRefused && !isMainMoved && !isBranchMoved {
		return mergeErr
	}
	// An overlapping pass may have merged first: its merge, not this refusal, is the outcome.
	merged, at, err = s.MergeRequests.State(ctx, project, record.Branch, commit)
	if err != nil {
		return err
	}
	var kind domain.GateEventType
	switch {
	case merged:
		record.Outcome, record.Commit, kind = domain.MergeMerged, at, domain.MainAdvanced
	case isMainMoved:
		record.Outcome, kind = domain.MergeMainMoved, domain.MainMoved
	case isBranchMoved:
		record.Outcome, kind = domain.MergeBranchMoved, domain.BranchMoved
	default:
		record.Outcome, record.ForgeStatus, kind = domain.MergeForgeRefused, refused.Status, domain.ForgeRefused
	}
	recorded, err := s.recordMerge(ctx, record, s.mergeEvent(item, record, kind))
	if err != nil || !recorded || record.Outcome != domain.MergeMainMoved {
		return err
	}
	if record.Attempt >= maxReverifications {
		refused := s.mergeEvent(item, record, domain.VerificationRefused)
		refused.Outcome, refused.Code = "", "reverification_limit"
		if err := s.GateEvents.Append(ctx, refused); err != nil {
			return &StorageError{Op: followOp, Err: err}
		}
		return nil
	}
	return s.startVerification(ctx, item.ID(), record.Branch, commit, record.Attempt+1)
}

// maxReverifications is the number of verifications started again after main moved, for one change.
const maxReverifications = 3

// mergeEvent is the event of type kind for the merge record of item.
func (s *Service) mergeEvent(item *domain.Item, record MergeRecord, kind domain.GateEventType) domain.GateEvent {
	return domain.GateEvent{
		Stream: s.gateStream(item), Type: kind, At: s.Now(), Run: string(record.Run), Branch: record.Branch,
		Commit: record.Commit, Base: record.Base, Image: record.Image, Outcome: string(record.Outcome),
		Status: record.ForgeStatus,
	}
}

// recordMerge writes the outcome of record with e; recorded is false when an overlapping pass recorded it first.
func (s *Service) recordMerge(ctx context.Context, record MergeRecord, e domain.GateEvent) (bool, error) {
	recorded, err := s.MergeRecords.RecordMerge(ctx, record.Run, record, e)
	if err != nil {
		return false, &StorageError{Op: followOp, Err: err}
	}
	return recorded, nil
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

// lastMerge is the record of the last merge link of linked, or nil when there is none or no MergeRecords. after is
// MergeMainMoved when that record has no outcome and the merge link before it on its branch reads main_moved.
func (s *Service) lastMerge(ctx context.Context, linked []RunLink) (last *MergeRecord, after domain.MergeOutcome, err error) {
	if s.MergeRecords == nil {
		return nil, "", nil
	}
	for i := len(linked) - 1; i >= 0; i-- {
		if linked[i].Kind != domain.MergeRun {
			continue
		}
		r, found, err := s.MergeRecords.MergeOf(ctx, linked[i].Run)
		if err != nil {
			return nil, "", &StorageError{Op: "read the last merge of an item", Err: err}
		}
		if !found {
			if last == nil {
				return nil, "", nil
			}
			continue
		}
		if last == nil {
			last = &r
			if r.Outcome != "" {
				return last, "", nil
			}
			continue
		}
		if r.Branch != last.Branch {
			continue
		}
		if r.Outcome == domain.MergeMainMoved {
			return last, domain.MergeMainMoved, nil
		}
		return last, "", nil
	}
	return last, "", nil
}
