package forgejo

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strings"

	"github.com/gplanchat/susan/internal/operator/application"
	"github.com/gplanchat/susan/internal/operator/domain"
	"github.com/gplanchat/susan/internal/repoprep"
)

// PlanSetup reads the repository "owner/name" on its default branch, through the contents API, and plans with repoprep what
// it lacks to follow the change cycle. Each update carries the blob it replaces.
func (a *Admin) PlanSetup(ctx context.Context, repository string) (application.SetupPlan, error) {
	if a.RunnerImage == "" {
		return application.SetupPlan{}, &application.RepositorySetupDisabledError{}
	}
	parsed, err := domain.ParseRepository(repository)
	if err != nil {
		return application.SetupPlan{}, err
	}
	if parsed.External() {
		return application.SetupPlan{}, &application.RepositoryExternalError{Repository: repository}
	}
	var repo struct {
		FullName      string `json:"full_name"`
		DefaultBranch string `json:"default_branch"`
	}
	status, err := a.call(ctx, "repository", http.MethodGet, "/repos/"+escapeRepository(parsed.String()), nil, &repo)
	if err == nil && status == http.StatusNotFound {
		return application.SetupPlan{}, &application.RepositoryUnknownError{Repository: repository}
	}
	if err := expect("repository", status, err, http.StatusOK); err != nil {
		return application.SetupPlan{}, err
	}
	if repo.FullName == "" {
		repo.FullName = parsed.String()
	}
	if repo.DefaultBranch == "" {
		repo.DefaultBranch = "main"
	}
	src := &contentsSource{ctx: ctx, admin: a, repository: repo.FullName, ref: repo.DefaultBranch, shas: map[string]string{}}
	result, err := repoprep.Plan(src, a.RunnerImage)
	if err != nil {
		return application.SetupPlan{}, err
	}
	plan := application.SetupPlan{Repository: repo.FullName, Branch: repo.DefaultBranch}
	for _, c := range result.Changes {
		plan.Files = append(plan.Files, application.SetupFile{
			Path: c.Path, Action: string(c.Action), Reason: string(c.Reason), Content: c.Content, SHA: src.shas[c.Path],
		})
	}
	return plan, nil
}

// CommitSetup commits the files of the plan in one commit on its branch (POST /repos/{owner}/{repo}/contents). The committer
// is the account of the admin token; the author is author, or that account. A 403 is a protection of the branch. A file changed since the plan read it is a 422
// of the forge, as a file created meanwhile: both mean the plan is outdated.
func (a *Admin) CommitSetup(ctx context.Context, plan application.SetupPlan, message string, author *application.Identity) (string, error) {
	var self struct {
		Login    string `json:"login"`
		Email    string `json:"email"`
		FullName string `json:"full_name"`
	}
	status, err := a.call(ctx, "user", http.MethodGet, "/user", nil, &self)
	if err := expect("user", status, err, http.StatusOK); err != nil {
		return "", err
	}
	committer := map[string]string{"name": self.Login, "email": self.Email}
	if self.FullName != "" {
		committer["name"] = self.FullName
	}
	writer := committer
	if author != nil {
		writer = map[string]string{"name": author.Name, "email": author.Email}
	}
	files := make([]map[string]string, 0, len(plan.Files))
	for _, f := range plan.Files {
		file := map[string]string{"operation": f.Action, "path": f.Path, "content": base64.StdEncoding.EncodeToString(f.Content)}
		if f.SHA != "" {
			file["sha"] = f.SHA
		}
		files = append(files, file)
	}
	var out struct {
		Commit struct {
			SHA string `json:"sha"`
		} `json:"commit"`
	}
	status, err = a.call(ctx, "commit", http.MethodPost, "/repos/"+escapeRepository(plan.Repository)+"/contents", map[string]any{
		"branch": plan.Branch, "message": message, "author": writer, "committer": committer, "files": files,
	}, &out)
	if err == nil && (status == http.StatusUnprocessableEntity || status == http.StatusConflict) {
		return "", &application.PreparationOutdatedError{Repository: plan.Repository, Err: &application.ForgeStatusError{Call: application.ForgeCallCommit, Status: status}}
	}
	if err == nil && status == http.StatusForbidden {
		return "", &application.DefaultBranchProtectedError{Repository: plan.Repository, Branch: plan.Branch, Err: &application.ForgeStatusError{Call: application.ForgeCallCommit, Status: status}}
	}
	if err := expect("commit", status, err, http.StatusCreated); err != nil {
		return "", err
	}
	return out.Commit.SHA, nil
}

func escapeRepository(full string) string {
	owner, name, _ := strings.Cut(full, "/")
	return url.PathEscape(owner) + "/" + url.PathEscape(name)
}

// contentsSource is a repoprep.Source over the contents API at one ref; it keeps the blob of each file it read.
type contentsSource struct {
	ctx        context.Context
	admin      *Admin
	repository string
	ref        string
	shas       map[string]string
}

func (s *contentsSource) read(path string) (json.RawMessage, bool, error) {
	var raw json.RawMessage
	segments := strings.Split(path, "/")
	for i, seg := range segments {
		segments[i] = url.PathEscape(seg)
	}
	status, err := s.admin.call(s.ctx, "contents", http.MethodGet,
		"/repos/"+escapeRepository(s.repository)+"/contents/"+strings.Join(segments, "/")+"?ref="+url.QueryEscape(s.ref), nil, &raw)
	if err == nil && status == http.StatusNotFound {
		return nil, false, nil
	}
	if err := expect("contents", status, err, http.StatusOK); err != nil {
		return nil, false, err
	}
	return raw, true, nil
}

func (s *contentsSource) File(path string) ([]byte, bool, error) {
	raw, found, err := s.read(path)
	if err != nil || !found {
		return nil, false, err
	}
	var file struct {
		Type, Encoding, Content, SHA string
	}
	if json.Unmarshal(raw, &file) != nil || file.Type != "file" {
		return nil, false, nil // a directory, a link or a submodule is not the file the plan reads
	}
	content, err := base64.StdEncoding.DecodeString(file.Content)
	if err != nil || file.Encoding != "base64" {
		return nil, false, &RequestError{Op: "contents", Err: errors.Join(errUnreadableContent, err)}
	}
	s.shas[path] = file.SHA
	return content, true, nil
}

func (s *contentsSource) Dir(path string) (bool, error) {
	raw, found, err := s.read(path)
	if err != nil || !found {
		return false, err
	}
	var entries []json.RawMessage
	return json.Unmarshal(raw, &entries) == nil && len(entries) > 0, nil
}

// errUnreadableContent is the cause of a file the contents API does not give in base64 (a file over its size limit).
var errUnreadableContent = &contentError{}

type contentError struct{}

func (*contentError) Error() string {
	return "The forge did not give the content of the file in base64."
}
