// Package forgejo is the driven adapter of the Forge port of the operator over the API v1 of Forgejo. With an admin token,
// it creates the service account of a project, makes it a collaborator of the repository and issues its token. Neither
// token is ever logged, returned in an error or kept: the issued one goes to the caller, which writes it into the Secret.
package forgejo

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/gplanchat/susan/internal/operator/application"
	"github.com/gplanchat/susan/internal/operator/domain"
)

// Admin administers one Forgejo server with a token of an administrator (scopes write:admin and write:repository).
type Admin struct {
	BaseURL string       // for example http://forgejo.nexus-forge.svc:3000, without /api/v1
	Token   string       // admin token, from a Secret mounted in the operator only
	Client  *http.Client // nil means a client with a 10 s timeout
	Now     func() time.Time
	// RunnerImage is the current runner-flow image of the cluster, written by the preparation of a repository; empty: the
	// preparation of repositories is off.
	RunnerImage string
}

// RequestError means a call to the forge did not complete: network, encoding. Op names the call; the cause is chained.
type RequestError struct {
	Op  string
	Err error
}

func (*RequestError) Error() string   { return "The call to the forge failed: see the cause." }
func (e *RequestError) Unwrap() error { return e.Err }

// call sends a JSON request and returns the status. basic, when set, is the user and password of a basic authentication
// in place of the admin token.
func (a *Admin) call(ctx context.Context, op, method, path string, body any, out any, basic ...string) (int, error) {
	var payload bytes.Buffer
	if body != nil {
		if err := json.NewEncoder(&payload).Encode(body); err != nil {
			return 0, &RequestError{Op: op, Err: err}
		}
	}
	req, err := http.NewRequestWithContext(ctx, method, a.BaseURL+"/api/v1"+path, &payload)
	if err != nil {
		return 0, &RequestError{Op: op, Err: err}
	}
	req.Header.Set("Content-Type", "application/json")
	if len(basic) == 2 {
		req.SetBasicAuth(basic[0], basic[1])
	} else {
		req.Header.Set("Authorization", "token "+a.Token)
	}
	client := a.Client
	if client == nil {
		client = &http.Client{Timeout: 10 * time.Second}
	}
	res, err := client.Do(req)
	if err != nil {
		return 0, &RequestError{Op: op, Err: err}
	}
	defer res.Body.Close()
	if out != nil && res.StatusCode/100 == 2 {
		if err := json.NewDecoder(res.Body).Decode(out); err != nil {
			return res.StatusCode, &RequestError{Op: op, Err: err}
		}
	}
	return res.StatusCode, nil
}

func expect(op string, status int, err error, ok ...int) error {
	if err != nil {
		return err
	}
	for _, s := range ok {
		if status == s {
			return nil
		}
	}
	// The names of the calls are those of application.ForgeCall: account, collaborator, token.
	return &application.ForgeStatusError{Call: application.ForgeCall(op), Status: status}
}

// password is a random password, used once and forgotten: the forge issues a token only to the basic authentication of
// its owner.
func password() (string, error) {
	b := make([]byte, 24)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

// EnsureAccount creates the service account when it does not exist. Its password is random and nobody knows it.
func (a *Admin) EnsureAccount(ctx context.Context, user string) error {
	status, err := a.call(ctx, "account", http.MethodGet, "/users/"+url.PathEscape(user), nil, nil)
	if err == nil && status == http.StatusOK {
		return nil
	}
	if err := expect("account", status, err, http.StatusNotFound); err != nil {
		return err
	}
	pass, err := password()
	if err != nil {
		return &RequestError{Op: "account", Err: err}
	}
	status, err = a.call(ctx, "account", http.MethodPost, "/admin/users", map[string]any{
		"username": user, "email": application.ForgeEmail(user), "password": pass,
		"must_change_password": false, "visibility": "private",
	}, nil)
	return expect("account", status, err, http.StatusCreated)
}

// Repository reads the repository "owner/name" with the admin token and returns its full name as the forge writes it.
// 404 is a repository the forge does not hold; a name of an external forge, or of another form, is never sent.
func (a *Admin) Repository(ctx context.Context, repository string) (string, bool, error) {
	parsed, err := domain.ParseRepository(repository)
	if err != nil {
		return "", false, err
	}
	if parsed.External() {
		return "", false, &application.RepositoryExternalError{Repository: repository}
	}
	owner, name, _ := strings.Cut(parsed.String(), "/")
	var repo struct {
		FullName string `json:"full_name"`
	}
	status, err := a.call(ctx, "repository", http.MethodGet, "/repos/"+url.PathEscape(owner)+"/"+url.PathEscape(name), nil, &repo)
	if err == nil && status == http.StatusNotFound {
		return "", false, nil
	}
	if err := expect("repository", status, err, http.StatusOK); err != nil {
		return "", false, err
	}
	if repo.FullName == "" {
		repo.FullName = parsed.String()
	}
	return repo.FullName, true, nil
}

// AddCollaborator gives the account the right to write into the repository "owner/name".
func (a *Admin) AddCollaborator(ctx context.Context, repository, user string) error {
	status, err := a.call(ctx, "collaborator", http.MethodPut, "/repos/"+repository+"/collaborators/"+url.PathEscape(user),
		map[string]string{"permission": "write"}, nil)
	return expect("collaborator", status, err, http.StatusNoContent, http.StatusOK)
}

// IssueToken sets a new random password on the account, then issues with it a token of scope write:repository. The
// password is forgotten at once.
func (a *Admin) IssueToken(ctx context.Context, user string) (string, error) {
	pass, err := password()
	if err != nil {
		return "", &RequestError{Op: "token", Err: err}
	}
	status, err := a.call(ctx, "token", http.MethodPatch, "/admin/users/"+url.PathEscape(user), map[string]any{
		"login_name": user, "source_id": 0, "password": pass, "must_change_password": false,
	}, nil)
	if err := expect("token", status, err, http.StatusOK); err != nil {
		return "", err
	}
	now := time.Now
	if a.Now != nil {
		now = a.Now
	}
	suffix, err := password()
	if err != nil {
		return "", &RequestError{Op: "token", Err: err}
	}
	var issued struct {
		SHA1 string `json:"sha1"`
		Name string `json:"name"`
	}
	// The name of a token is unique per account: the date and a random part keep two rotations of the same second apart.
	status, err = a.call(ctx, "token", http.MethodPost, "/users/"+url.PathEscape(user)+"/tokens", map[string]any{
		"name": "nexus-" + now().UTC().Format("20060102150405") + "-" + suffix[:6], "scopes": []string{"write:repository"},
	}, &issued, user, pass)
	if err := expect("token", status, err, http.StatusCreated); err != nil {
		return "", err
	}
	if issued.SHA1 == "" {
		return "", &application.ForgeStatusError{Call: application.ForgeCallToken, Status: status}
	}
	if err := a.dropOtherTokens(ctx, user, pass, issued.Name); err != nil {
		return "", err
	}
	return issued.SHA1, nil
}

// dropOtherTokens deletes the tokens of the account but the one just issued: a rotation leaves a single valid token.
func (a *Admin) dropOtherTokens(ctx context.Context, user, pass, keep string) error {
	var tokens []struct {
		Name string `json:"name"`
	}
	status, err := a.call(ctx, "token", http.MethodGet, "/users/"+url.PathEscape(user)+"/tokens", nil, &tokens, user, pass)
	if err := expect("token", status, err, http.StatusOK); err != nil {
		return err
	}
	for _, t := range tokens {
		if t.Name == keep {
			continue
		}
		status, err := a.call(ctx, "token", http.MethodDelete, "/users/"+url.PathEscape(user)+"/tokens/"+url.PathEscape(t.Name), nil, nil, user, pass)
		if err := expect("token", status, err, http.StatusNoContent, http.StatusNotFound); err != nil {
			return err
		}
	}
	return nil
}
