package forgejo

import (
	"context"
	"net/url"
	"strconv"

	"github.com/gplanchat/susan/internal/projects/application"
)

// Branches reads the default branch of a repository (GET /repos/{r}) and the head of each branch (GET /repos/{r}/branches,
// page after page). An empty repository has no branch: its branches are not read.
func (f *Forge) Branches(ctx context.Context, repository string) (application.BranchHeads, error) {
	var repo repositoryJSON
	if err := f.get(ctx, "/repos/"+repository, nil, &repo); err != nil {
		return application.BranchHeads{}, err
	}
	out := application.BranchHeads{Default: repo.DefaultBranch, Heads: map[string]string{}}
	if repo.Empty {
		return out, nil
	}
	for page := 1; ; page++ {
		var batch []struct {
			Name   string `json:"name"`
			Commit struct {
				ID string `json:"id"`
			} `json:"commit"`
		}
		q := url.Values{"limit": {strconv.Itoa(pageSize)}, "page": {strconv.Itoa(page)}}
		if err := f.get(ctx, "/repos/"+repository+"/branches", q, &batch); err != nil {
			return application.BranchHeads{}, err
		}
		for _, b := range batch {
			out.Heads[b.Name] = b.Commit.ID
		}
		if len(batch) < pageSize {
			return out, nil
		}
	}
}

// Ahead counts the commits of head that base does not hold (GET /repos/{r}/compare/{base}...{head}), without the files and
// the signatures of the commits.
func (f *Forge) Ahead(ctx context.Context, repository, base, head string) (int, error) {
	var compare struct {
		TotalCommits int `json:"total_commits"`
	}
	q := url.Values{"files": {"false"}, "verification": {"false"}}
	if err := f.get(ctx, "/repos/"+repository+"/compare/"+escapePath(base)+"..."+escapePath(head), q, &compare); err != nil {
		return 0, err
	}
	return compare.TotalCommits, nil
}

var _ application.BranchReader = (*Forge)(nil)
