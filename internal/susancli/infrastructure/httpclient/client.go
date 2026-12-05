// Package httpclient talks to the HTTP API of the operator (api/operator/openapi.yaml).
package httpclient

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"time"

	"github.com/gplanchat/susan/internal/susancli/application"
	"github.com/gplanchat/susan/internal/susancli/domain"
)

const maxBody = 4 << 20

// Codes the operator (relayed) or the dashboard may answer with; any other reads as an unreachable dashboard.
var known = map[string]bool{
	"unauthorized": true, "project_unknown": true, "input_invalid": true, "run_unknown": true, "run_terminal": true, "unreachable": true,
	"operator_unreachable": true, "operator_unauthorized": true, "item_mismatch": true, "item_ambiguous": true, "run_not_started": true,
	"stack_unsupported": true, "stack_invalid": true,
}

// refusalCodes are the codes of an operator refusal that a run_not_started takes as its own.
var refusalCodes = map[string]bool{"project_unknown": true, "input_invalid": true}

type Client struct {
	endpoint domain.Endpoint
	token    string
	http     *http.Client
}

func New(endpoint domain.Endpoint, token string, client *http.Client) *Client {
	return &Client{endpoint: endpoint, token: token, http: client}
}

func (c *Client) Submit(ctx context.Context, s application.Submission) (domain.Submitted, error) {
	body := struct {
		Project   string            `json:"project"`
		Workflow  string            `json:"workflow"`
		Inputs    map[string]string `json:"inputs,omitempty"`
		Item      string            `json:"item,omitempty"`
		Requester string            `json:"requester,omitempty"`
	}{s.Project, s.Workflow, s.Inputs, s.Item, s.Requester}
	var answer struct {
		Run         domain.Run `json:"run"`
		Item        string     `json:"item"`
		ItemCreated bool       `json:"itemCreated"`
	}
	err := c.call(ctx, http.MethodPost, "/api/runs", nil, body, s.Project, &answer)
	var remote *application.DashboardError
	if errors.As(err, &remote) {
		switch remote.Code {
		case "item_unknown", "item_mismatch":
			remote.Subject = s.Item
		case "item_ambiguous":
			remote.Change = s.Inputs["change"]
		}
	}
	return domain.Submitted{Run: answer.Run, Item: answer.Item, ItemCreated: answer.ItemCreated}, err
}

func (c *Client) Get(ctx context.Context, id string) (domain.Run, error) {
	var run domain.Run
	err := c.call(ctx, http.MethodGet, "/api/operator/v1/runs/"+url.PathEscape(id), nil, nil, id, &run)
	return run, err
}

func (c *Client) Cancel(ctx context.Context, id string) (domain.Run, error) {
	var run domain.Run
	err := c.call(ctx, http.MethodPost, "/api/operator/v1/runs/"+url.PathEscape(id)+"/cancel", nil, nil, id, &run)
	return run, err
}

func (c *Client) List(ctx context.Context, f application.ListFilter) ([]domain.Run, error) {
	query := url.Values{}
	if f.Project != "" {
		query.Set("project", f.Project)
	}
	if f.State != "" {
		query.Set("state", f.State)
	}
	var list struct {
		Runs []domain.Run `json:"runs"`
	}
	err := c.call(ctx, http.MethodGet, "/api/operator/v1/runs", query, nil, f.Project, &list)
	return list.Runs, err
}

// CheckStack asks the operator, through the relay of the dashboard, for a dry run of a stack.
func (c *Client) CheckStack(ctx context.Context, check domain.StackCheck) (domain.StackReport, error) {
	var report domain.StackReport
	err := c.call(ctx, http.MethodPost, "/api/operator/v1/stacks/check", nil, check, check.Project, &report)
	return report, err
}

func (c *Client) call(ctx context.Context, method, path string, query url.Values, body any, subject string, out any) error {
	resp, err := c.open(ctx, method, path, query, body, "application/json", subject)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxBody))
	if err != nil {
		return &application.DashboardError{Code: "unreachable", Subject: subject, Err: err}
	}
	if err := json.Unmarshal(data, out); err != nil {
		return &application.DashboardError{Code: "unreachable", Subject: subject, Err: err}
	}
	return nil
}

// open sends the request and returns the response of a 2xx answer; the caller closes its body. Any other answer is
// a *DashboardError.
func (c *Client) open(ctx context.Context, method, path string, query url.Values, body any, accept, subject string) (*http.Response, error) {
	fail := func(code string, cause error) error {
		return &application.DashboardError{Code: code, Subject: subject, Err: cause}
	}
	target := c.endpoint.URL(path)
	if len(query) > 0 {
		target += "?" + query.Encode()
	}
	var payload io.Reader
	if body != nil {
		data, err := json.Marshal(body)
		if err != nil {
			return nil, fail("unreachable", err)
		}
		payload = bytes.NewReader(data)
	}
	req, err := http.NewRequestWithContext(ctx, method, target, payload)
	if err != nil {
		return nil, fail("unreachable", err)
	}
	req.Header.Set("Authorization", "Bearer "+c.token)
	req.Header.Set("Accept", accept)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, fail("unreachable", err)
	}
	if resp.StatusCode/100 != 2 {
		defer resp.Body.Close()
		data, _ := io.ReadAll(io.LimitReader(resp.Body, maxBody)) // a body that cannot be read leaves the status alone
		e := decodeError(resp.StatusCode, data)
		e.Subject = subject
		return nil, e
	}
	return resp, nil
}

func (c *Client) Usage(ctx context.Context, q application.UsageQuery) (domain.Usage, error) {
	query := url.Values{"project": {q.Project}}
	if !q.Since.IsZero() {
		query.Set("since", q.Since.UTC().Format(time.RFC3339))
	}
	if !q.Until.IsZero() {
		query.Set("until", q.Until.UTC().Format(time.RFC3339))
	}
	var usage domain.Usage
	err := c.call(ctx, http.MethodGet, "/api/operator/v1/usage", query, nil, q.Project, &usage)
	return usage, err
}

func (c *Client) Follow(ctx context.Context, id string, yield func(domain.Event) error) error {
	cut := func(cause error) error {
		return &application.DashboardError{Code: "unreachable", Subject: id, Err: cause}
	}
	resp, err := c.open(ctx, http.MethodGet, "/api/operator/v1/runs/"+url.PathEscape(id)+"/events", nil, nil, "application/x-ndjson", id)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	lines := bufio.NewScanner(resp.Body)
	lines.Buffer(nil, maxBody)
	for lines.Scan() {
		if len(bytes.TrimSpace(lines.Bytes())) == 0 {
			continue
		}
		var ev domain.Event
		if err := json.Unmarshal(lines.Bytes(), &ev); err != nil {
			return cut(err)
		}
		if err := yield(ev); err != nil {
			return err
		}
		if ev.State.Terminal() {
			return nil
		}
	}
	return cut(lines.Err()) // nil Err: the stream ended before a terminal state
}

// decodeError reads the two error forms: {"error": {"code"}} of the operator, relayed as it is, and the problem
// document of the dashboard (code, items, refusal). A 401 without a known code stays unauthorized (a proxy in front
// of the dashboard may answer it); anything else the client cannot explain reads as unreachable.
func decodeError(status int, data []byte) *application.DashboardError {
	var body struct {
		Code  string `json:"code"`
		Error struct {
			Code    string `json:"code"`
			Problem string `json:"problem"`
			File    string `json:"file"`
		} `json:"error"`
		Items   []string             `json:"items"`
		Refusal *application.Refusal `json:"refusal"`
	}
	_ = json.Unmarshal(data, &body) // a proxy page or an empty body leaves the status alone
	code := body.Error.Code
	if code == "" {
		code = body.Code
	}
	switch {
	case code == "item_not_found":
		return &application.DashboardError{Code: "item_unknown"}
	case code == "run_not_started" && body.Refusal != nil && refusalCodes[body.Refusal.Code]:
		return &application.DashboardError{Code: body.Refusal.Code}
	case code == "run_not_started":
		return &application.DashboardError{Code: code, Refusal: body.Refusal}
	case code == "item_ambiguous":
		return &application.DashboardError{Code: code, Items: body.Items}
	case known[code]:
		return &application.DashboardError{Code: code, Problem: body.Error.Problem, File: body.Error.File}
	case status == http.StatusUnauthorized:
		return &application.DashboardError{Code: "unauthorized"}
	}
	return &application.DashboardError{Code: "unreachable"}
}
