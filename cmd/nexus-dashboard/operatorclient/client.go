// Package operatorclient calls the HTTP API of the operator (api/operator/openapi.yaml) for the dashboard.
package operatorclient

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/gplanchat/susan/cmd/nexus-dashboard/wiring"
	projapp "github.com/gplanchat/susan/internal/projects/application"
	projdomain "github.com/gplanchat/susan/internal/projects/domain"
)

// Client speaks to the operator with its access token.
type Client struct {
	BaseURL string
	Token   string
	HTTP    *http.Client // nil: a client without Timeout; each call sets its own deadline through its context
	// Timeout bounds each call but MergeAt and the preparation (15 s when zero); MergeTimeout bounds MergeAt (75 s when zero).
	Timeout, MergeTimeout time.Duration
	// Prepare makes the calls that prepare the project of a repository, which run every step of the preparation before they
	// answer. nil: the transport of HTTP with PrepareTimeout.
	Prepare *http.Client
}

var (
	_ wiring.Operator       = (*Client)(nil)
	_ projapp.MergeRequests = (*Client)(nil)
)

// State says whether commit of branch is already on the default branch of project.
func (c *Client) State(ctx context.Context, project, branch, commit string) (bool, string, error) {
	var b struct {
		Merged       bool   `json:"merged"`
		MergedCommit string `json:"mergedCommit"`
	}
	query := url.Values{"branch": {branch}, "commit": {commit}}.Encode()
	err := c.merge(ctx, c.Timeout, project, 0, http.MethodGet, "/merge-requests/state?"+query, nil, &b)
	return b.Merged, b.MergedCommit, err
}

// Open returns the number of the open merge request of branch into the default branch of project.
func (c *Client) Open(ctx context.Context, project, branch string) (int, error) {
	var b struct {
		Number int `json:"number"`
	}
	err := c.merge(ctx, c.Timeout, project, 0, http.MethodPost, "/merge-requests", map[string]string{"branch": branch}, &b)
	return b.Number, err
}

// MergeAt merges the merge request number of project at commit and returns the merged commit.
func (c *Client) MergeAt(ctx context.Context, project string, number int, commit string) (string, error) {
	var b struct {
		MergedCommit string `json:"mergedCommit"`
	}
	timeout := c.MergeTimeout
	if timeout == 0 {
		timeout = 75 * time.Second // the 60 s wait of the operator, then 15 s for the merge of the forge (design D3)
	}
	path := "/merge-requests/" + strconv.Itoa(number) + "/merge"
	err := c.merge(ctx, timeout, project, number, http.MethodPost, path, map[string]string{"commit": commit}, &b)
	return b.MergedCommit, err
}

// merge calls a merge request route of project and translates a refusal into the errors of the projects application.
func (c *Client) merge(ctx context.Context, timeout time.Duration, project string, number int, method, path string, body, out any) error {
	status, raw, err := c.within(ctx, timeout, method, "/v1/projects/"+url.PathEscape(project)+path, body)
	if err != nil {
		return &projapp.OperatorUnreachableError{Err: err}
	}
	if status == http.StatusOK {
		if err := json.Unmarshal(raw, out); err != nil {
			return &projapp.OperatorUnreachableError{Err: &DecodeError{Err: err}}
		}
		return nil
	}
	refused := refusal(status, raw)
	switch {
	case status == http.StatusConflict && refused.Code == "not_fast_forward":
		return &projapp.MainMovedError{Err: refused}
	case status == http.StatusConflict && refused.Code == "head_moved":
		return &projapp.BranchMovedError{Err: refused}
	case status == http.StatusBadGateway && refused.Code == "forge_refused":
		var doc struct {
			Error struct{ Status int }
		}
		_ = json.Unmarshal(raw, &doc) // refusal read the same document; a missing status stays 0
		return &projapp.MergeRefusedError{Code: refused.Code, Status: doc.Error.Status, Err: refused}
	case status == http.StatusBadRequest && refused.Code == "branch_not_mergeable",
		status == http.StatusNotFound && refused.Code == "merge_request_not_found":
		return &projapp.MergeRefusedError{Code: refused.Code, Status: status, Err: refused}
	case status == http.StatusBadGateway && refused.Code == "forge_unavailable":
		return &projapp.ForgeUnavailableError{Repository: project, Err: refused}
	case status == http.StatusBadGateway && refused.Code == "merge_pending":
		return &projapp.MergePendingError{Project: project, Number: number, Err: refused}
	case status == http.StatusBadGateway && refused.Code == "gate_not_configured":
		return &projapp.GateNotConfiguredError{Err: refused}
	}
	return &projapp.OperatorUnreachableError{Err: refused}
}

type runBody struct {
	ID       string `json:"id"`
	Project  string `json:"project"`
	Workflow string `json:"workflow"`
	State    string `json:"state"`
	Warnings []struct {
		Severity string `json:"severity"`
		Service  string `json:"service"`
		Feature  string `json:"feature"`
		Reason   string `json:"reason"`
		Detail   string `json:"detail"`
	} `json:"warnings"`
	Cancellation *struct {
		Cause string `json:"cause"`
	} `json:"cancellation"`
	Push struct {
		Status  string `json:"status"`
		Commit  string `json:"commit"`
		Message string `json:"message"`
	} `json:"push"`
	Steps []struct {
		Name   string `json:"name"`
		Status string `json:"status"`
	} `json:"steps"`
}

func (b runBody) info() wiring.RunInfo {
	info := wiring.RunInfo{ID: b.ID, Project: b.Project, Workflow: b.Workflow, State: b.State,
		Push: wiring.Push{Status: b.Push.Status, Commit: b.Push.Commit}, PushMessage: b.Push.Message}
	if b.Cancellation != nil {
		info.CancelCause = b.Cancellation.Cause
	}
	for _, s := range b.Steps {
		if s.Status == "failed" {
			info.FailedStep = s.Name
		}
	}
	for _, w := range b.Warnings {
		info.Warnings = append(info.Warnings, wiring.StackWarning{Severity: w.Severity, Service: w.Service, Feature: w.Feature, Reason: w.Reason, Detail: w.Detail})
	}
	return info
}

// Run reads a run. A 404 is found false.
func (c *Client) Run(ctx context.Context, id string) (wiring.RunInfo, bool, error) {
	status, raw, err := c.do(ctx, http.MethodGet, "/v1/runs/"+url.PathEscape(id), nil)
	switch {
	case err != nil:
		return wiring.RunInfo{}, false, err
	case status == http.StatusNotFound:
		return wiring.RunInfo{}, false, nil
	case status/100 != 2:
		return wiring.RunInfo{}, false, &StatusError{HTTPStatus: status}
	}
	var b runBody
	if err := json.Unmarshal(raw, &b); err != nil {
		return wiring.RunInfo{}, false, &DecodeError{Err: err}
	}
	return b.info(), true, nil
}

// Submit asks for a run of a workflow.
func (c *Client) Submit(ctx context.Context, req wiring.SubmitRequest) (wiring.RunInfo, error) {
	body := map[string]any{"project": req.Project, "workflow": req.Workflow, "inputs": req.Inputs}
	if req.Stack != nil {
		body["stack"] = stackBody(req.Stack)
	}
	status, raw, err := c.do(ctx, http.MethodPost, "/v1/runs", body)
	if err != nil {
		return wiring.RunInfo{}, err
	}
	if status != http.StatusCreated {
		return wiring.RunInfo{}, refusal(status, raw)
	}
	var b runBody
	if err := json.Unmarshal(raw, &b); err != nil {
		return wiring.RunInfo{}, &DecodeError{Err: err}
	}
	info := b.info()
	info.Document = raw
	return info, nil
}

// stackBody is the stack of a request as the operator reads it.
func stackBody(st *wiring.Stack) map[string]any {
	body := map[string]any{
		"compose": st.Compose, "files": st.Files, "profiles": st.Profiles, "allow_root": st.AllowRoot,
		"repository": map[string]string{"url": st.Repository.URL, "ref": st.Repository.Ref},
	}
	if st.Image != "" {
		body["image"] = st.Image
	}
	return body
}

// Resume submits a run that takes up req.Predecessor.
func (c *Client) Resume(ctx context.Context, req wiring.ResumeRequest) (wiring.RunInfo, error) {
	body := map[string]any{
		"project": req.Project, "workflow": req.Workflow, "inputs": req.Inputs,
		"resume": map[string]string{"predecessor": req.Predecessor, "from": req.From},
	}
	if req.Stack != nil {
		body["stack"] = stackBody(req.Stack)
	}
	status, raw, err := c.do(ctx, http.MethodPost, "/v1/runs", body)
	if err != nil {
		return wiring.RunInfo{}, err
	}
	if status != http.StatusCreated {
		return wiring.RunInfo{}, refusal(status, raw)
	}
	var b runBody
	if err := json.Unmarshal(raw, &b); err != nil {
		return wiring.RunInfo{}, &DecodeError{Err: err}
	}
	return b.info(), nil
}

// Cancel asks the operator to stop a run.
func (c *Client) Cancel(ctx context.Context, id string) error {
	status, _, err := c.do(ctx, http.MethodPost, "/v1/runs/"+url.PathEscape(id)+"/cancel", nil)
	if err != nil {
		return err
	}
	if status/100 != 2 {
		return &StatusError{HTTPStatus: status}
	}
	return nil
}

// CancelRun asks the operator to stop a run on behalf of a person, and translates its answer into errors of the projects
// application.
func (c *Client) CancelRun(ctx context.Context, run projdomain.RunID) error {
	err := c.Cancel(ctx, string(run))
	var status *StatusError
	switch {
	case err == nil:
		return nil
	case !errors.As(err, &status):
		return &projapp.OperatorUnreachableError{Run: run, Err: err}
	case status.HTTPStatus == http.StatusNotFound:
		return &projapp.RunNotFoundError{Run: run, Err: err}
	case status.HTTPStatus == http.StatusConflict:
		return &projapp.RunFinishedError{Run: run, Err: err}
	case status.HTTPStatus == http.StatusServiceUnavailable:
		return &projapp.OperatorUnreachableError{Run: run, Err: err}
	}
	return err
}

// Projects reads the list of the projects of the operator and their repositories.
func (c *Client) Projects(ctx context.Context) ([]projapp.ProjectRepository, error) {
	status, raw, err := c.do(ctx, http.MethodGet, "/v1/projects", nil)
	if err != nil {
		return nil, err
	}
	if status != http.StatusOK {
		return nil, refusal(status, raw)
	}
	var b struct {
		Projects []struct {
			Name, Repository string
			Gated            bool
		} `json:"projects"`
	}
	if err := json.Unmarshal(raw, &b); err != nil {
		return nil, &DecodeError{Err: err}
	}
	list := make([]projapp.ProjectRepository, 0, len(b.Projects))
	for _, p := range b.Projects {
		list = append(list, projapp.ProjectRepository{Project: p.Name, Repository: p.Repository, Gated: p.Gated})
	}
	return list, nil
}

func (c *Client) do(ctx context.Context, method, path string, body any) (int, []byte, error) {
	return c.within(ctx, c.Timeout, method, path, body)
}

// within makes a call with HTTP bounded by timeout, 15 s when zero.
func (c *Client) within(ctx context.Context, timeout time.Duration, method, path string, body any) (int, []byte, error) {
	if timeout == 0 {
		timeout = 15 * time.Second
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	client := c.HTTP
	if client == nil {
		client = &http.Client{}
	}
	return c.doWith(ctx, client, method, path, body)
}

func (c *Client) doWith(ctx context.Context, client *http.Client, method, path string, body any) (int, []byte, error) {
	var reader io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			return 0, nil, &RequestError{Op: "encode the request", Err: err}
		}
		reader = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, method, strings.TrimRight(c.BaseURL, "/")+path, reader)
	if err != nil {
		return 0, nil, &RequestError{Op: "build the request", Err: err}
	}
	req.Header.Set("Authorization", "Bearer "+c.Token)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := client.Do(req)
	if err != nil {
		return 0, nil, &RequestError{Op: "call the operator", Err: err}
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return 0, nil, &RequestError{Op: "read the answer", Err: err}
	}
	return resp.StatusCode, raw, nil
}

// RequestError means the call did not reach the operator or its answer could not be read; the cause is chained.
type RequestError struct {
	Op  string
	Err error
}

func (*RequestError) Error() string   { return "The operator could not be called: see the cause." }
func (e *RequestError) Unwrap() error { return e.Err }

// StatusError means the operator answered with a status the dashboard does not handle. The token is never in it. Code, Title
// and Hint are what the operator said of its refusal, when its answer is the error document of its contract.
type StatusError struct {
	HTTPStatus        int
	Code, Title, Hint string
	// Project, Step and Cause are what the operator said of a failed preparation (project_not_ready); empty otherwise.
	Project, Step, Cause string
}

func (*StatusError) Error() string { return "The operator refused the call." }

// Refusal gives what the operator said of its refusal, for the person who starts the run; the title is empty when the
// answer was not the error document of the operator.
func (e *StatusError) Refusal() (code, title, hint string) { return e.Code, e.Title, e.Hint }

// LogValue gives a log what the operator said of its refusal: the message stays fixed, the context is in these fields.
func (e *StatusError) LogValue() slog.Value {
	attrs := []slog.Attr{slog.String("msg", e.Error()), slog.Int("status", e.HTTPStatus), slog.String("code", e.Code),
		slog.String("title", e.Title), slog.String("hint", e.Hint)}
	if e.Step != "" || e.Cause != "" {
		attrs = append(attrs, slog.String("project", e.Project), slog.String("step", e.Step), slog.String("cause", e.Cause))
	}
	return slog.GroupValue(attrs...)
}

// refusal reads the error document of the operator, so that the person who started the run learns why it was refused.
func refusal(status int, raw []byte) *StatusError {
	e := &StatusError{HTTPStatus: status}
	var doc struct {
		Error struct{ Code, Title, Hint, Project, Step, Cause string }
	}
	if json.Unmarshal(raw, &doc) == nil {
		e.Code, e.Title, e.Hint = doc.Error.Code, doc.Error.Title, doc.Error.Hint
		e.Project, e.Step, e.Cause = doc.Error.Project, doc.Error.Step, doc.Error.Cause
	}
	return e
}

// DecodeError means the answer of the operator is not the document of its contract.
type DecodeError struct{ Err error }

func (*DecodeError) Error() string   { return "The answer of the operator is not the expected document." }
func (e *DecodeError) Unwrap() error { return e.Err }

// Status gives the HTTP status the operator answered.
func (e *StatusError) Status() int { return e.HTTPStatus }

var _ projapp.Budgets = (*Client)(nil)

type capReadingBody struct {
	Spent     uint64  `json:"spent"`
	Cap       *uint64 `json:"cap"`
	Remaining int64   `json:"remaining"`
	Share     int     `json:"share"`
	State     string  `json:"state"`
}

type budgetBody struct {
	Project       string         `json:"project"`
	MonthEnd      time.Time      `json:"month_end"`
	Tokens        capReadingBody `json:"tokens"`
	Euros         capReadingBody `json:"euros"`
	CancelledRuns []string       `json:"cancelled_runs"`
	History       []struct {
		At     time.Time `json:"at"`
		Author string    `json:"author"`
		Kind   string    `json:"kind"`
		Old    *uint64   `json:"old"`
		New    *uint64   `json:"new"`
	} `json:"history"`
}

func (b budgetBody) reading() projapp.BudgetReading {
	r := projapp.BudgetReading{
		Project: b.Project, MonthEnd: b.MonthEnd,
		Tokens: projapp.CapReading(b.Tokens), Euros: projapp.CapReading(b.Euros),
		CancelledRuns: b.CancelledRuns,
	}
	for _, h := range b.History {
		r.History = append(r.History, projapp.CapChange{At: h.At, Author: h.Author, Kind: h.Kind, Old: h.Old, New: h.New})
	}
	return r
}

// List reads the budgets of every project that has one; an entry the operator cannot read carries its refusal.
func (c *Client) List(ctx context.Context) ([]projapp.BudgetEntry, error) {
	status, raw, err := c.do(ctx, http.MethodGet, "/v1/budgets", nil)
	if err != nil {
		return nil, err
	}
	if status != http.StatusOK {
		return nil, refusal(status, raw)
	}
	var b struct {
		Budgets []struct {
			Project string      `json:"project"`
			Reading *budgetBody `json:"reading"`
			Error   *struct {
				Code  string `json:"code"`
				Title string `json:"title"`
				Hint  string `json:"hint"`
			} `json:"error"`
		} `json:"budgets"`
	}
	if err := json.Unmarshal(raw, &b); err != nil {
		return nil, &DecodeError{Err: err}
	}
	list := make([]projapp.BudgetEntry, 0, len(b.Budgets))
	for _, e := range b.Budgets {
		entry := projapp.BudgetEntry{Project: e.Project}
		if e.Reading != nil {
			r := e.Reading.reading()
			entry.Reading = &r
		}
		if e.Error != nil {
			entry.Refusal = &projapp.Refusal{Code: e.Error.Code, Title: e.Error.Title, Hint: e.Error.Hint}
		}
		list = append(list, entry)
	}
	return list, nil
}

// Get reads the budget of a project.
func (c *Client) Get(ctx context.Context, project string) (projapp.BudgetReading, error) {
	return c.budget(ctx, http.MethodGet, project, nil)
}

// SetCaps changes the monthly caps of a project in the name of author.
func (c *Client) SetCaps(ctx context.Context, project string, u projapp.CapsUpdate, author string) (projapp.BudgetReading, error) {
	return c.budget(ctx, http.MethodPut, project, map[string]any{"tokens": u.Tokens, "euros_micros": u.EurosMicros, "author": author})
}

func (c *Client) budget(ctx context.Context, method, project string, body any) (projapp.BudgetReading, error) {
	status, raw, err := c.do(ctx, method, "/v1/projects/"+url.PathEscape(project)+"/budget", body)
	if err != nil {
		return projapp.BudgetReading{}, err
	}
	if status != http.StatusOK {
		return projapp.BudgetReading{}, refusal(status, raw)
	}
	var b budgetBody
	if err := json.Unmarshal(raw, &b); err != nil {
		return projapp.BudgetReading{}, &DecodeError{Err: err}
	}
	return b.reading(), nil
}
