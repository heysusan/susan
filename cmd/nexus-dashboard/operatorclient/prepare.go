package operatorclient

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/gplanchat/susan/cmd/nexus-dashboard/wiring"
)

// PrepareTimeout is how long the dashboard waits for the operator to prepare the project of a repository. The operator answers
// once every step is done (namespace, queue, policy, role, certificate, account and token of the forge, credentials), which
// takes longer than the other calls and their 15 s.
const PrepareTimeout = 60 * time.Second

var _ wiring.RepositoryPreparer = (*Client)(nil)

// PrepareRepository asks the operator to make repository ("owner/name" on the forge of the cluster) a project, or to resume the
// preparation of its project, and gives the name of that project. A refusal of the operator becomes the refusal of the
// wiring that tells the person what to do, with the answer of the operator as its cause.
func (c *Client) PrepareRepository(ctx context.Context, repository string) (string, error) {
	owner, name, _ := strings.Cut(repository, "/")
	path := "/v1/repositories/" + url.PathEscape(owner) + "/" + url.PathEscape(name) + "/project"
	status, raw, err := c.doWith(ctx, c.prepareClient(), http.MethodPost, path, nil)
	if err != nil {
		return "", &wiring.ProjectPreparationUnansweredError{Repository: repository, Err: err}
	}
	if status == http.StatusOK || status == http.StatusCreated {
		var b struct {
			Project string `json:"project"`
		}
		if err := json.Unmarshal(raw, &b); err != nil || b.Project == "" {
			return "", &DecodeError{Err: err}
		}
		return b.Project, nil
	}
	refused := refusal(status, raw)
	switch refused.Code {
	case "repository_unknown":
		return "", &wiring.RepositoryUnknownError{Repository: repository, Err: refused}
	case "repository_external":
		return "", &wiring.RepositoryExternalError{Repository: repository, Err: refused}
	case "repository_invalid":
		return "", &wiring.RepositoryInvalidError{Repository: repository, Err: refused}
	case "forge_refused":
		return "", &wiring.ProjectForgeRefusedError{Repository: repository, Err: refused}
	case "admin_disabled":
		return "", &wiring.ProjectPreparationDisabledError{Repository: repository, Err: refused}
	case "project_not_ready":
		return "", &wiring.ProjectNotReadyError{Repository: repository, Project: refused.Project, Step: refused.Step, Cause: refused.Cause, Err: refused}
	}
	return "", refused
}

// prepareClient is Prepare, or a client on the transport of HTTP that waits PrepareTimeout.
func (c *Client) prepareClient() *http.Client {
	if c.Prepare != nil {
		return c.Prepare
	}
	client := http.Client{}
	if c.HTTP != nil {
		client = *c.HTTP
	}
	client.Timeout = PrepareTimeout
	return &client
}
