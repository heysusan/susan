package main

import (
	"context"
	"net/http"
	"strings"

	"github.com/gplanchat/susan/cmd/nexus-dashboard/wiring"
	"github.com/gplanchat/susan/internal/projects/ui/httpapi"
	"github.com/gplanchat/susan/internal/repoprep"
)

// repositoryPreparer gives the HTTP adapter the readiness and the preparation of the wiring.
type repositoryPreparer struct{ readiness wiring.RepositoryReadiness }

func (p repositoryPreparer) Readiness(ctx context.Context, repository string) (string, repoprep.Result, error) {
	r, err := p.readiness.Readiness(ctx, repository)
	return r.Branch, r.Result, err
}

func (p repositoryPreparer) Prepare(ctx context.Context, repository string, files []httpapi.PreparedFile, author *httpapi.Author) (httpapi.Preparation, error) {
	in := make([]wiring.PreparationFile, len(files))
	for i, f := range files {
		in[i] = wiring.PreparationFile{Path: f.Path, Action: f.Action}
	}
	var by *wiring.Author
	if author != nil {
		by = &wiring.Author{Name: author.Name, Email: author.Email}
	}
	got, err := p.readiness.Prepare(ctx, repository, in, by)
	if err != nil {
		return httpapi.Preparation{}, err
	}
	out := httpapi.Preparation{Branch: got.Branch, Commit: got.Commit}
	for _, f := range got.Files {
		out.Files = append(out.Files, httpapi.PreparedFile{Path: f.Path, Action: f.Action})
	}
	return out, nil
}

// signedInAuthor names the person from the headers the sign-in sets (oauth2-proxy with --set-xauthrequest, copied by the
// forwardAuth of the Ingress over any header of the same name the browser sent). Without an address, the operator signs.
// ponytail: the headers are trusted only with NEXUS_DASHBOARD_SSO; a pod that calls the Service directly could set them,
// which the NetworkPolicy of the dashboard closes, and which would only change the author of a commit.
func signedInAuthor(r *http.Request) *httpapi.Author {
	email := strings.TrimSpace(r.Header.Get("X-Auth-Request-Email"))
	if email == "" {
		return nil
	}
	name := strings.TrimSpace(r.Header.Get("X-Auth-Request-User"))
	if name == "" {
		name = email
	}
	return &httpapi.Author{Name: name, Email: email}
}
