package operatorclient

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"strings"

	"github.com/gplanchat/susan/cmd/nexus-dashboard/wiring"
)

// PrepareRepositoryFiles asks the operator to commit the files the person confirmed on the default branch of repository
// ("owner/name"). The operator plans them again and reads and commits them, which takes longer than the 15 s of the other
// calls: the call waits PrepareTimeout.
func (c *Client) PrepareRepositoryFiles(ctx context.Context, repository string, files []wiring.PreparationFile, author *wiring.Author) (wiring.PreparationResult, error) {
	type file struct {
		Path   string `json:"path"`
		Action string `json:"action"`
	}
	body := struct {
		Files  []file `json:"files"`
		Author *struct {
			Name  string `json:"name"`
			Email string `json:"email"`
		} `json:"author,omitempty"`
	}{Files: make([]file, 0, len(files))}
	for _, f := range files {
		body.Files = append(body.Files, file{Path: f.Path, Action: f.Action})
	}
	if author != nil {
		body.Author = &struct {
			Name  string `json:"name"`
			Email string `json:"email"`
		}{author.Name, author.Email}
	}
	owner, name, _ := strings.Cut(repository, "/")
	path := "/v1/repositories/" + url.PathEscape(owner) + "/" + url.PathEscape(name) + "/preparation"
	status, raw, err := c.doWith(ctx, c.prepareClient(), http.MethodPost, path, body)
	if err != nil {
		return wiring.PreparationResult{}, &wiring.PreparationUnansweredError{Repository: repository, Err: err}
	}
	if status == http.StatusOK || status == http.StatusCreated {
		var b struct {
			Branch string `json:"branch"`
			Commit string `json:"commit"`
			Files  []file `json:"files"`
		}
		if err := json.Unmarshal(raw, &b); err != nil {
			return wiring.PreparationResult{}, &DecodeError{Err: err}
		}
		out := wiring.PreparationResult{Branch: b.Branch, Commit: b.Commit}
		for _, f := range b.Files {
			out.Files = append(out.Files, wiring.PreparationFile{Path: f.Path, Action: f.Action})
		}
		return out, nil
	}
	refused := refusal(status, raw)
	if refused.Code == "preparation_outdated" {
		return wiring.PreparationResult{}, &wiring.PreparationOutdatedError{Repository: repository, Err: refused}
	}
	return wiring.PreparationResult{}, refused
}
