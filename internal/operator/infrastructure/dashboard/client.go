// Package dashboard is the operator's Driven Adapter for nexus-dashboard, the control plane of the requests: it hands over
// the questions of a run, the tokens a workflow reports and the state file of a suspended run, and fetches the state file
// of the run to resume. It follows api/openapi.yaml, on the entry points a pod used to call itself.
package dashboard

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/gplanchat/susan/internal/operator/application"
	"github.com/gplanchat/susan/internal/operator/domain"
)

// maxState is the size nexus-dashboard accepts for a state file.
const maxState = 8 << 20

// RunTokens gives the token that nexus-dashboard expects for a run. The operator holds the key that signs it.
type RunTokens interface {
	Token(run domain.RunID) string
}

// Client calls nexus-dashboard under URL, which ends with the base path of its API (/api).
type Client struct {
	URL    string
	Tokens RunTokens
	HTTP   *http.Client // nil means a client with a 10 s timeout
}

var (
	_ application.Requests   = (*Client)(nil)
	_ application.StateFiles = (*Client)(nil)
	_ application.Reports    = (*Client)(nil)
)

// UnreachableError tells that nexus-dashboard did not answer; the cause is chained.
type UnreachableError struct {
	Op  string
	Err error
}

func (*UnreachableError) Error() string   { return "The dashboard did not answer the operator." }
func (e *UnreachableError) Unwrap() error { return e.Err }

// RefusedError tells that nexus-dashboard answered with a status that is not a success. Its body is never kept: it may
// quote what the run sent.
type RefusedError struct {
	Op     string
	Status int
}

func (*RefusedError) Error() string { return "The dashboard refused what the operator handed over." }

// EncodingError tells that a message could not be written as JSON; the cause is chained.
type EncodingError struct {
	Op  string
	Err error
}

func (*EncodingError) Error() string {
	return "The operator could not encode a message for the dashboard."
}
func (e *EncodingError) Unwrap() error { return e.Err }

type ask struct {
	RunID       string   `json:"run_id"`
	QuestionID  string   `json:"question_id,omitempty"`
	Kind        string   `json:"kind"`
	Question    string   `json:"question"`
	Options     []string `json:"options,omitempty"`
	Recommended string   `json:"recommended,omitempty"`
	ResumeStep  string   `json:"resume_step"`
}

func (c *Client) Deposit(ctx context.Context, _ domain.ProjectID, id domain.RunID, req application.Request) error {
	const op = "deposit a request"
	body, err := json.Marshal(ask{
		RunID: string(id), QuestionID: req.QuestionID, Kind: req.Kind, Question: req.Question, Options: req.Options,
		Recommended: req.Recommended, ResumeStep: req.ResumeStep,
	})
	if err != nil {
		return &EncodingError{Op: op, Err: err}
	}
	_, err = c.do(ctx, op, http.MethodPost, id, "requests", "application/json", body)
	return err
}

type usage struct {
	RunID        string  `json:"run_id"`
	Step         string  `json:"step"`
	Provider     string  `json:"provider,omitempty"`
	Model        string  `json:"model,omitempty"`
	TotalTokens  uint64  `json:"total_tokens"`
	InputTokens  *uint64 `json:"input_tokens,omitempty"`
	OutputTokens *uint64 `json:"output_tokens,omitempty"`
}

// Report sends the tokens of a step. The split between input and output goes only when the source gave it.
func (c *Client) Report(ctx context.Context, _ domain.ProjectID, id domain.RunID, r application.UsageReport) error {
	const op = "report tokens"
	u := usage{RunID: string(id), Step: r.Step, Provider: r.Usage.Provider, Model: r.Usage.Model, TotalTokens: r.Usage.Total}
	if r.Usage.BreakdownKnown {
		u.InputTokens, u.OutputTokens = &r.Usage.Input, &r.Usage.Output
	}
	body, err := json.Marshal(u)
	if err != nil {
		return &EncodingError{Op: op, Err: err}
	}
	_, err = c.do(ctx, op, http.MethodPost, id, "usage", "application/json", body)
	return err
}

func (c *Client) Put(ctx context.Context, _ domain.ProjectID, id domain.RunID, file application.StateFile) error {
	_, err := c.do(ctx, "send a state file", http.MethodPut, id, "state", "application/octet-stream", file.Content)
	return err
}

// Get fetches the state file that nexus-dashboard keeps for the run. A 404 is a *application.StateFileNotFoundError.
func (c *Client) Get(ctx context.Context, _ domain.ProjectID, id domain.RunID) ([]byte, error) {
	const op = "fetch a state file"
	content, err := c.do(ctx, op, http.MethodGet, id, "state", "", nil)
	if err != nil {
		var refused *RefusedError
		if errors.As(err, &refused) && refused.Status == http.StatusNotFound {
			return nil, &application.StateFileNotFoundError{Run: id, Err: err}
		}
		return nil, err
	}
	return content, nil
}

// do sends one request about a run, with the token of that run, and returns the body of a successful answer.
func (c *Client) do(ctx context.Context, op, method string, id domain.RunID, resource, contentType string, body []byte) ([]byte, error) {
	target := strings.TrimRight(c.URL, "/") + "/runs/" + url.PathEscape(string(id)) + "/" + resource
	req, err := http.NewRequestWithContext(ctx, method, target, bytes.NewReader(body))
	if err != nil {
		return nil, &UnreachableError{Op: op, Err: err}
	}
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	req.Header.Set("Authorization", "Bearer "+c.Tokens.Token(id))
	client := c.HTTP
	if client == nil {
		client = &http.Client{Timeout: 10 * time.Second}
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, &UnreachableError{Op: op, Err: err}
	}
	defer resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		return nil, &RefusedError{Op: op, Status: resp.StatusCode}
	}
	content, err := io.ReadAll(io.LimitReader(resp.Body, maxState+1))
	if err != nil {
		return nil, &UnreachableError{Op: op, Err: err}
	}
	if len(content) > maxState {
		return nil, &RefusedError{Op: op, Status: http.StatusRequestEntityTooLarge}
	}
	return content, nil
}
