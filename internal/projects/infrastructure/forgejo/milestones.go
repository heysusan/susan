package forgejo

import (
	"context"
	"net/url"
	"strconv"
	"time"

	"github.com/gplanchat/susan/internal/projects/application"
	"github.com/gplanchat/susan/internal/projects/domain"
)

type milestoneJSON struct {
	ID    int64      `json:"id"`
	Title string     `json:"title"`
	State string     `json:"state"`
	DueOn *time.Time `json:"due_on"`
}

// Milestones lists the open and closed milestones of a repository, through GET /repos/{owner}/{repo}/milestones?state=all,
// page after page until a short one. Forgejo serves this list under the issue scope of the token: a token without it is
// answered 403, returned as a StatusError.
func (f *Forge) Milestones(ctx context.Context, repository string) ([]application.ForgeMilestone, error) {
	var out []application.ForgeMilestone
	for page := 1; ; page++ {
		var batch []milestoneJSON
		q := url.Values{"state": {"all"}, "limit": {strconv.Itoa(pageSize)}, "page": {strconv.Itoa(page)}}
		if err := f.get(ctx, "/repos/"+repository+"/milestones", q, &batch); err != nil {
			return nil, err
		}
		for _, m := range batch {
			ms := application.ForgeMilestone{ID: domain.MilestoneID(m.ID), Title: m.Title, Closed: m.State == "closed"}
			if m.DueOn != nil {
				ms.DueOn = m.DueOn.UTC()
			}
			out = append(out, ms)
		}
		if len(batch) < pageSize {
			return out, nil
		}
	}
}

type organizationJSON struct {
	Username string `json:"username"`
	Name     string `json:"name"` // older servers give the login here only
}

// Organizations lists the names of the organisations the token sees, through GET /orgs, page after page until a short one.
func (f *Forge) Organizations(ctx context.Context) ([]string, error) {
	var out []string
	for page := 1; ; page++ {
		var batch []organizationJSON
		q := url.Values{"limit": {strconv.Itoa(pageSize)}, "page": {strconv.Itoa(page)}}
		if err := f.get(ctx, "/orgs", q, &batch); err != nil {
			return nil, err
		}
		for _, o := range batch {
			if o.Username != "" {
				out = append(out, o.Username)
			} else {
				out = append(out, o.Name)
			}
		}
		if len(batch) < pageSize {
			return out, nil
		}
	}
}
