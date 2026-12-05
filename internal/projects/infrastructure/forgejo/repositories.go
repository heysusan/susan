package forgejo

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/gplanchat/susan/internal/projects/application"
)

type repositoryJSON struct {
	Name          string     `json:"name"`
	FullName      string     `json:"full_name"`
	Private       bool       `json:"private"`
	Archived      bool       `json:"archived"`
	Mirror        bool       `json:"mirror"`
	Empty         bool       `json:"empty"`
	DefaultBranch string     `json:"default_branch"`
	UpdatedAt     *time.Time `json:"updated_at"`
	Owner         *struct {
		Login string `json:"login"`
	} `json:"owner"`
}

// Repositories lists every repository the token can see, through GET /repos/search, page after page until an empty one. The
// search wraps its list in {"ok": true, "data": [...]}.
func (f *Forge) Repositories(ctx context.Context) ([]application.ForgeRepository, error) {
	var out []application.ForgeRepository
	for page := 1; ; page++ {
		var batch struct {
			Data []repositoryJSON `json:"data"`
		}
		q := url.Values{"limit": {strconv.Itoa(pageSize)}, "page": {strconv.Itoa(page)}}
		if err := f.get(ctx, "/repos/search", q, &batch); err != nil {
			return nil, err
		}
		if len(batch.Data) == 0 {
			return out, nil
		}
		for _, r := range batch.Data {
			out = append(out, repositoryOf(r))
		}
	}
}

func repositoryOf(r repositoryJSON) application.ForgeRepository {
	owner, name, _ := strings.Cut(r.FullName, "/")
	if r.Owner != nil && r.Owner.Login != "" {
		owner = r.Owner.Login
	}
	if r.Name != "" {
		name = r.Name
	}
	out := application.ForgeRepository{
		Owner: owner, Name: name, FullName: r.FullName, Private: r.Private, Archived: r.Archived,
		Mirror: r.Mirror, Empty: r.Empty, DefaultBranch: r.DefaultBranch,
	}
	if r.UpdatedAt != nil {
		out.UpdatedAt = r.UpdatedAt.UTC()
	}
	return out
}

var (
	_ application.RepositoryLister   = (*Forge)(nil)
	_ application.MilestoneLister    = (*Forge)(nil)
	_ application.OrganizationLister = (*Forge)(nil)
)

// DefaultBranch reads the default branch of the repository "owner/name". found is false for a repository the forge does not
// know, or that the token cannot see.
func (f *Forge) DefaultBranch(ctx context.Context, repository string) (branch string, found bool, err error) {
	var r repositoryJSON
	if err := f.get(ctx, "/repos/"+repository, nil, &r); err != nil {
		var status *StatusError
		if errors.As(err, &status) && status.Status == http.StatusNotFound {
			return "", false, nil
		}
		return "", false, err
	}
	if r.DefaultBranch == "" {
		r.DefaultBranch = "main"
	}
	return r.DefaultBranch, true, nil
}
