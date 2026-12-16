package wiring

import (
	"context"
	"log/slog"
	"time"

	projapp "github.com/gplanchat/susan/internal/projects/application"
	projdomain "github.com/gplanchat/susan/internal/projects/domain"
	runsapp "github.com/gplanchat/susan/internal/runs/application"
	runsdomain "github.com/gplanchat/susan/internal/runs/domain"
)

// mergeDeadline covers the longest follow-up pass: Run, State and Open at 15 s each, MergeAt at 75 s, a second State at 15 s.
const mergeDeadline = 150 * time.Second

// MergeFinisher records the outcome of a finished merge run; *application.Service satisfies it.
type MergeFinisher interface {
	FinishMerge(ctx context.Context, run projdomain.RunID, end projapp.MergeRunEnd) error
}

// MergeFollowUp follows up each finished merge run, and the pending ones after a restart (design D5).
type MergeFollowUp struct {
	Next   runsapp.EventPublisher
	Merges projapp.MergeRecords
	Op     Operator
	Finish MergeFinisher
	Log    *slog.Logger
}

var _ runsapp.EventPublisher = (*MergeFollowUp)(nil)

// Publish passes the batch on, then follows up each finished merge run apart from the event.
func (m *MergeFollowUp) Publish(ctx context.Context, events []runsdomain.Event) error {
	var err error
	if m.Next != nil {
		err = m.Next.Publish(ctx, events)
	}
	for _, event := range events {
		if finished, ok := event.(runsdomain.RunFinished); ok {
			go m.follow(context.WithoutCancel(ctx), projdomain.RunID(finished.RunID))
		}
	}
	return err
}

// Sweep follows up every pending merge record whose run has ended.
func (m *MergeFollowUp) Sweep(ctx context.Context) {
	pending, err := m.Merges.PendingMerges(ctx)
	if err != nil {
		m.Log.Warn("merge sweep: cannot list the pending merges", "err", err)
		return
	}
	for _, record := range pending {
		m.follow(ctx, record.Run)
	}
}

// follow reads the run of a merge link without outcome and, once it has ended, applies FinishMerge. A verified link goes
// to FinishMerge with no operator call, for its advance. A link that is not a merge, or that has a final outcome, is left
// without an operator call.
func (m *MergeFollowUp) follow(ctx context.Context, run projdomain.RunID) {
	ctx, cancel := context.WithTimeout(ctx, mergeDeadline)
	defer cancel()
	record, found, err := m.Merges.MergeOf(ctx, run)
	if err != nil {
		m.Log.Warn("merge follow-up: cannot read the merge record", "run", run, "err", err)
		return
	}
	if !found || (record.Outcome != "" && record.Outcome != projdomain.MergeVerified) {
		return
	}
	if record.Outcome == projdomain.MergeVerified {
		m.finish(ctx, run, record.Item, projapp.MergeRunEnd{})
		return
	}
	info, found, err := m.Op.Run(ctx, string(run))
	if err != nil {
		m.Log.Warn("merge follow-up: cannot read the run", "item", record.Item, "run", run, "err", err)
		return
	}
	if !found {
		return
	}
	switch info.State {
	case "queued", "starting", "running":
		return
	}
	m.finish(ctx, run, record.Item, projapp.MergeRunEnd{State: info.State, PushStatus: info.Push.Status, PushCommit: info.Push.Commit,
		PushMessage: info.PushMessage, FailedStep: info.FailedStep})
}

func (m *MergeFollowUp) finish(ctx context.Context, run projdomain.RunID, item projdomain.ItemID, end projapp.MergeRunEnd) {
	if err := m.Finish.FinishMerge(ctx, run, end); err != nil {
		m.Log.Warn("merge follow-up: no outcome recorded", "item", item, "run", run, "err", err)
	}
}
