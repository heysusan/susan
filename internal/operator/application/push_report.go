package application

import (
	"strings"

	"github.com/gplanchat/susan/internal/operator/domain"
)

// mergeWorkflow is the workflow whose push comes from the push container instead of the agent.
const mergeWorkflow = "merge-change"

// ParsePushReport reads the line the push container of a merge-change run writes: the status, the branch, the commit and
// the message, separated by tabs. It returns nil for an empty line, a line with another number of fields, or a status
// outside the push statuses.
func ParsePushReport(line string) *domain.Push {
	fields := strings.Split(strings.TrimSuffix(line, "\n"), "\t")
	if len(fields) != 4 {
		return nil
	}
	switch s := domain.PushStatus(fields[0]); s {
	case domain.PushPushed, domain.PushUnchanged, domain.PushDefaultBranch, domain.PushDetached, domain.PushRejected, domain.PushFailed:
		return &domain.Push{Status: s, Branch: fields[1], Commit: fields[2], Message: fields[3]}
	}
	return nil
}
