package wiring

import (
	"context"

	projapp "github.com/gplanchat/susan/internal/projects/application"
	projdomain "github.com/gplanchat/susan/internal/projects/domain"
)

// ReviewRecord reads the EGM review record of a change of a project; found is false when the change has none. The record of
// the drafting branch wins over the one of the main branch; a record under the archive folder is not read.
func (r *ChangeReader) ReviewRecord(ctx context.Context, project, change string) (projdomain.ReviewRecord, bool, error) {
	repository, ok := r.repository(project)
	if !ok {
		return projdomain.ReviewRecord{}, false, nil
	}
	mainBranch, draftingBranch := r.mainBranch(), "docs/propose-"+change
	heads := map[string]string{}
	for _, branch := range []string{draftingBranch, mainBranch} {
		sha, found, err := r.Files.Commit(ctx, repository, branch)
		if err != nil {
			return projdomain.ReviewRecord{}, false, &ReviewRecordReadError{Repository: repository, Change: change, Err: err}
		}
		if found {
			heads[branch] = sha
		}
	}
	return r.reviewAt(ctx, repository, change, heads, []string{draftingBranch, mainBranch})
}

// reviewAt reads and parses egm-review.json of a change on the first of branches whose head is known and that has the file.
// A forge error is wrapped in a *ReviewRecordReadError; a parse error is returned as is.
func (r *ChangeReader) reviewAt(ctx context.Context, repository, change string, heads map[string]string, branches []string) (projdomain.ReviewRecord, bool, error) {
	for _, branch := range branches {
		sha, ok := heads[branch]
		if !ok {
			continue
		}
		content, found, err := r.Files.File(ctx, repository, sha, "openspec/changes/"+change+"/egm-review.json")
		if err != nil {
			return projdomain.ReviewRecord{}, false, &ReviewRecordReadError{Repository: repository, Change: change, Err: err}
		}
		if !found {
			continue
		}
		record, err := projdomain.ParseReviewRecord(content)
		if err != nil {
			return projdomain.ReviewRecord{}, false, err
		}
		return record, true, nil
	}
	return projdomain.ReviewRecord{}, false, nil
}

var _ projapp.ReviewRecordReader = (*ChangeReader)(nil)

// ReviewRecordReadError means the EGM review record of a change could not be read on the forge; Err says why.
type ReviewRecordReadError struct {
	Repository, Change string
	Err                error
}

func (*ReviewRecordReadError) Error() string {
	return "The EGM review record of the change could not be read on the forge."
}
func (e *ReviewRecordReadError) Unwrap() error { return e.Err }
