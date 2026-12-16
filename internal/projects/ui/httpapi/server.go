// Package httpapi is the driving adapter that serves the items, requests and agent operations of api/openapi.yaml. api.gen.go
// is generated from that contract (see generate.go); this file translates between it and the application. The forge webhook is
// in webhook.go: its signature covers the raw body, which a decoded request no longer has.
package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"slices"
	"strings"
	"time"

	openapi_types "github.com/oapi-codegen/runtime/types"

	"github.com/gplanchat/susan/internal/projects/application"
	"github.com/gplanchat/susan/internal/projects/domain"
)

// ProblemBase prefixes the type of every problem of the dashboard; the relay of cmd/nexus-dashboard uses it too.
const ProblemBase = "https://nexus-dashboard.example/problems/"

// ClientTokenTitle and ClientTokenDetail are the text of the 401 problem of the client token (design D4), written once here
// and reused by the relay.
const (
	ClientTokenTitle  = "Client token missing or invalid"
	ClientTokenDetail = "The client token is missing or wrong. Send the client token of the dashboard in an Authorization: Bearer header."
)

// RunAuth says whether a token belongs to a run. The operator makes the tokens; the composition root lends this check.
type RunAuth interface {
	Valid(run, token string) bool
}

// RunUsage is the tokens of a step.
type RunUsage struct {
	Step, Provider, Model                  string
	TotalTokens, InputTokens, OutputTokens int
}

// RunRelay hands the usage of a run to the context that follows the runs. found is false for an unknown run.
type RunRelay interface {
	Usage(ctx context.Context, run string, u RunUsage) (found bool, err error)
}

// Server serves the operations of the contract.
type Server struct {
	svc   *application.Service
	auth  RunAuth
	relay RunRelay
	log   *slog.Logger
	// OperatorAuth, when set, accepts the identity of nexus-operator on the routes of a run: the operator hands over what
	// the run sent. The token of the run stays accepted while pods still call these routes themselves.
	OperatorAuth RunAuth
	// Roots, when set, maps a run that resumes another to the first run of its chain. The questions, the state file and the
	// numbering of the questions belong to that root run; the token stays the one of the run that calls.
	Roots interface {
		Root(ctx context.Context, run domain.RunID) (root domain.RunID, found bool, err error)
	}
	// Operator is who a person's action is recorded as: v0 has no accounts.
	Operator domain.Creator
	// ClientAuth checks the client token that POST /runs requires. Nil refuses every order.
	ClientAuth interface{ Valid(token string) bool }
	// LocalWrites says whether a request may start or cancel a run (design D9). Nil: every write passes; build sets it.
	LocalWrites func(*http.Request) bool
	// Repositories lists the repositories of the forge. Nil serves an empty list in the state unavailable, as without forge.
	Repositories interface {
		List(f application.RepositoryFilter) application.RepositoryList
	}
	// Preparer reads the readiness of a repository and has its preparation committed. Nil answers readiness_unavailable.
	Preparer RepositoryPreparer
	// PullRequests opens the pull requests of the build branches. Nil answers pull_requests_unavailable.
	PullRequests PullRequestOpener
	// Author names the person who sends a request, from the sign-in; nil, or a nil result, leaves the commit of a
	// preparation to the account of the operator and records a budget write under the author local.
	Author func(*http.Request) *Author
}

func NewServer(svc *application.Service, auth RunAuth, relay RunRelay, log *slog.Logger) *Server {
	return &Server{svc: svc, auth: auth, relay: relay, log: log, Operator: domain.Creator{Kind: domain.Human, Name: "dashboard"}}
}

type requestKey struct{}

// Handler serves the routes of the contract, at the root.
func (s *Server) Handler() http.Handler {
	keepRequest := func(next StrictHandlerFunc, _ string) StrictHandlerFunc {
		return func(ctx context.Context, w http.ResponseWriter, r *http.Request, req any) (any, error) {
			return next(context.WithValue(ctx, requestKey{}, r), w, r, req)
		}
	}
	strict := NewStrictHandlerWithOptions(s, []StrictMiddlewareFunc{keepRequest}, StrictHTTPServerOptions{
		RequestErrorHandlerFunc:  func(w http.ResponseWriter, _ *http.Request, _ error) { writeProblem(w, invalidBody()) },
		ResponseErrorHandlerFunc: s.fail,
	})
	return sameSite(s.writeGate(HandlerWithOptions(strict, StdHTTPServerOptions{
		ErrorHandlerFunc: func(w http.ResponseWriter, _ *http.Request, err error) {
			if missing := (*RequiredParamError)(nil); errors.As(err, &missing) {
				writeProblem(w, missingParameter())
				return
			}
			writeProblem(w, invalidBody())
		},
	})))
}

// authenticate checks the bearer token of the request against the run: the identity of the operator for this run, or
// the token of the run. The token is never logged nor echoed.
func (s *Server) authenticate(ctx context.Context, run string) error {
	r, _ := ctx.Value(requestKey{}).(*http.Request)
	if r == nil || s.auth == nil {
		return &unauthorizedError{}
	}
	token, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	if !ok || token == "" || run == "" {
		return &unauthorizedError{}
	}
	if s.OperatorAuth != nil && s.OperatorAuth.Valid(run, token) {
		return nil
	}
	if !s.auth.Valid(run, token) {
		return &unauthorizedError{}
	}
	return nil
}

// root is the run that owns the questions and the state file of run: its chain root, or run itself.
func (s *Server) root(ctx context.Context, run string) (domain.RunID, error) {
	if s.Roots == nil {
		return domain.RunID(run), nil
	}
	root, found, err := s.Roots.Root(ctx, domain.RunID(run))
	if err != nil {
		return "", err
	}
	if !found {
		return domain.RunID(run), nil
	}
	return root, nil
}

type unauthorizedError struct{}

func (*unauthorizedError) Error() string {
	return "The run token is missing or does not belong to the run."
}

func (s *Server) ListItems(ctx context.Context, req ListItemsRequestObject) (ListItemsResponseObject, error) {
	f := application.ItemFilter{}
	if t := req.Params.Type; t != nil {
		f.Type = domain.ItemType(*t)
	}
	if st := req.Params.Status; st != nil {
		if !st.Valid() {
			return ListItems400ApplicationProblemPlusJSONResponse{InvalidRequestApplicationProblemPlusJSONResponse(problem(
				http.StatusBadRequest, "unknown-status", "Unknown status", ProblemCodeUnknownStatus,
				"The status filter is not a known status. Use backlog, ready, in-progress, awaiting-answer, in-review or done."))}, nil
		}
		f.Status = domain.Status(*st)
	}
	if p := req.Params.Parent; p != nil {
		f.Parent = domain.ItemID(*p)
	}
	if c := req.Params.IncludeClosed; c != nil {
		f.IncludeClosed = *c
	}
	p := req.Params
	shared, err := itemFilterOf(p.Client, p.Repository, p.Priority, p.Milestone)
	if err != nil {
		return nil, err
	}
	f.Clients, f.Repositories, f.Priorities, f.Milestone = shared.Clients, shared.Repositories, shared.Priorities, shared.Milestone
	limit := derefInt(p.Limit)
	if p.Limit != nil && (limit < 1 || limit > 500) {
		return nil, &invalidFilterError{Param: "limit"}
	}
	page, err := s.svc.ListItemsPage(ctx, f, application.PageRequest{Limit: limit, Cursor: deref(p.Cursor)})
	if err != nil {
		return nil, err
	}
	out := ItemList{Items: make([]Item, 0, len(page.Items))}
	for _, v := range page.Items {
		out.Items = append(out.Items, s.itemOf(v))
	}
	out.NextCursor = optional(page.NextCursor)
	return ListItems200JSONResponse(out), nil
}

func (s *Server) CreateItem(ctx context.Context, req CreateItemRequestObject) (CreateItemResponseObject, error) {
	if req.Body == nil {
		return nil, &invalidBodyError{}
	}
	by := s.Operator
	if run := req.Params.XNexusRun; run != nil && *run != "" {
		if err := s.authenticate(ctx, *run); err != nil {
			return nil, err
		}
		by = domain.Creator{Kind: domain.Agent, Name: *run}
	}
	b := req.Body
	n := application.NewItem{
		Type: domain.ItemType(b.Type), Title: b.Title, Priority: domain.Priority(b.Priority),
		Description: deref(b.Description), Parent: domain.ItemID(deref(b.Parent)), Change: deref(b.Change), ExternalRef: deref(b.ExternalRef),
		Project: deref(b.Project),
	}
	if b.Milestone != nil {
		n.Milestone = domain.MilestoneID(*b.Milestone)
	}
	if b.BlockedBy != nil {
		for _, id := range *b.BlockedBy {
			n.BlockedBy = append(n.BlockedBy, domain.ItemID(id))
		}
	}
	v, err := s.svc.CreateItem(ctx, n, by)
	if err != nil {
		return nil, err
	}
	return CreateItem201JSONResponse(s.itemOf(v)), nil
}

func (s *Server) GetItem(ctx context.Context, req GetItemRequestObject) (GetItemResponseObject, error) {
	v, requests, err := s.svc.GetItem(ctx, domain.ItemID(req.Id))
	if err != nil {
		return nil, err
	}
	detail := ItemDetail{Requests: make([]Request, 0, len(requests))}
	base := s.itemOf(v)
	detail.Id, detail.Type, detail.Title, detail.Description, detail.Priority = base.Id, base.Type, base.Title, base.Description, base.Priority
	detail.Parent, detail.Change, detail.BlockedBy, detail.Creator, detail.ExternalRef = base.Parent, base.Change, base.BlockedBy, base.Creator, base.ExternalRef
	detail.Status, detail.Blocked, detail.Project, detail.Runs, detail.Progress = base.Status, base.Blocked, base.Project, base.Runs, base.Progress
	detail.ClosedAt, detail.CloseReason, detail.StoppedForBudget, detail.LastMerge = base.ClosedAt, base.CloseReason, base.StoppedForBudget, base.LastMerge
	detail.Client, detail.Repository, detail.Milestone, detail.BuildBranch, detail.Gated = base.Client, base.Repository, base.Milestone, base.BuildBranch, base.Gated
	for _, q := range requests {
		detail.Requests = append(detail.Requests, s.requestOf(q))
	}
	return GetItem200JSONResponse(detail), nil
}

// GetItemGate gives whether the project of an item is gated and the gate events of its change.
func (s *Server) GetItemGate(ctx context.Context, req GetItemGateRequestObject) (GetItemGateResponseObject, error) {
	g, err := s.svc.Gate(ctx, domain.ItemID(req.Id))
	if err != nil {
		return nil, err
	}
	out := Gate{Gated: g.Gated, Events: make([]GateEvent, 0, len(g.Events))}
	for _, e := range g.Events {
		event := GateEvent{
			Type: GateEventType(e.Type), At: e.At, Run: optional(e.Run), Branch: optional(e.Branch), Commit: optional(e.Commit),
			Base: optional(e.Base), Image: optional(e.Image), Author: optional(e.Author), Outcome: optional(e.Outcome),
			Code: optional(e.Code), Cause: optional(e.Cause),
		}
		if e.Status != 0 {
			event.Status = &e.Status
		}
		if len(e.Paths) > 0 {
			event.Paths = &e.Paths
		}
		out.Events = append(out.Events, event)
	}
	return GetItemGate200JSONResponse(out), nil
}

func (s *Server) GetItemReview(ctx context.Context, req GetItemReviewRequestObject) (GetItemReviewResponseObject, error) {
	record, err := s.svc.ItemReview(ctx, domain.ItemID(req.Id))
	if err != nil {
		return nil, err
	}
	out := ReviewRecord{Run: optional(record.Run), Commit: optional(record.Commit), Status: optional(record.Status), Findings: make([]ReviewFinding, 0, len(record.Findings))}
	counts := record.Counts()
	out.Counts.Blocking, out.Counts.NonBlocking, out.Counts.Nitpick = counts.Blocking, counts.NonBlocking, counts.Nitpick
	for _, f := range record.Findings {
		finding := ReviewFinding{Reviewer: f.Reviewer, Label: f.Label, Scope: f.Scope, Finding: f.Finding, Recommendation: f.Recommendation, RawSeverity: f.RawSeverity}
		if f.Severity != "" {
			severity := ReviewFindingSeverity(f.Severity)
			finding.Severity = &severity
		}
		out.Findings = append(out.Findings, finding)
	}
	return GetItemReview200JSONResponse(out), nil
}

// GrantItemWaiver records a waiver of a gate for the change of an item and logs it with the address of the connection.
func (s *Server) GrantItemWaiver(ctx context.Context, req GrantItemWaiverRequestObject) (GrantItemWaiverResponseObject, error) {
	if req.Body == nil {
		return nil, &invalidBodyError{}
	}
	b := req.Body
	days := 30
	if b.Days != nil {
		days = *b.Days
	}
	w, err := s.svc.GrantWaiver(ctx, domain.ItemID(req.Id), b.Gate, b.Reason, b.Author, days)
	if err != nil {
		return nil, err
	}
	remote := ""
	if r, _ := ctx.Value(requestKey{}).(*http.Request); r != nil {
		remote = r.RemoteAddr
	}
	s.log.InfoContext(ctx, "waiver granted", "item", req.Id, "gate", w.Gate, "author", w.Author,
		"expires", w.Expires.Format(time.DateOnly), "remote", remote)
	return GrantItemWaiver201JSONResponse(s.waiverOf(w)), nil
}

// ListItemWaivers lists the waivers of the change of an item, newest first.
func (s *Server) ListItemWaivers(ctx context.Context, req ListItemWaiversRequestObject) (ListItemWaiversResponseObject, error) {
	ws, err := s.svc.ListWaivers(ctx, domain.ItemID(req.Id))
	if err != nil {
		return nil, err
	}
	out := WaiverList{Waivers: make([]Waiver, 0, len(ws))}
	for _, w := range ws {
		out.Waivers = append(out.Waivers, s.waiverOf(w))
	}
	return ListItemWaivers200JSONResponse(out), nil
}

func (s *Server) waiverOf(w domain.Waiver) Waiver {
	return Waiver{Gate: w.Gate, Reason: w.Reason, Author: w.Author, Granted: openapi_types.Date{Time: w.Granted},
		Expires: openapi_types.Date{Time: w.Expires}, Valid: w.Valid(s.svc.Now())}
}

func (s *Server) ConfirmItem(ctx context.Context, req ConfirmItemRequestObject) (ConfirmItemResponseObject, error) {
	v, err := s.svc.ConfirmItem(ctx, domain.ItemID(req.Id), s.Operator)
	if err != nil {
		return nil, err
	}
	return ConfirmItem200JSONResponse(s.itemOf(v)), nil
}

func (s *Server) UpdateItem(ctx context.Context, req UpdateItemRequestObject) (UpdateItemResponseObject, error) {
	if req.Body == nil {
		return nil, &invalidBodyError{}
	}
	b := req.Body
	if b.Project == nil && b.Priority == nil && b.Milestone == nil {
		return nil, &invalidBodyError{}
	}
	c := application.ItemChanges{Project: b.Project}
	if b.Priority != nil {
		p := domain.Priority(*b.Priority)
		c.Priority = &p
	}
	if b.Milestone != nil {
		m := domain.MilestoneID(*b.Milestone)
		c.Milestone = &m
	}
	v, err := s.svc.UpdateItem(ctx, domain.ItemID(req.Id), c)
	if err != nil {
		return nil, err
	}
	return UpdateItem200JSONResponse(s.itemOf(v)), nil
}

func (s *Server) CloseItem(ctx context.Context, req CloseItemRequestObject) (CloseItemResponseObject, error) {
	if req.Body == nil {
		return nil, &invalidBodyError{}
	}
	v, err := s.svc.CloseItem(ctx, domain.ItemID(req.Id), deref(req.Body.Reason))
	if err != nil {
		return nil, err
	}
	return CloseItem200JSONResponse(s.itemOf(v)), nil
}

func (s *Server) StartItemRun(ctx context.Context, req StartItemRunRequestObject) (StartItemRunResponseObject, error) {
	if req.Body == nil || req.Body.Project == "" || req.Body.Workflow == "" {
		return nil, &invalidBodyError{}
	}
	spec := application.StartSpec{Project: req.Body.Project, Workflow: req.Body.Workflow}
	if req.Body.Inputs != nil {
		spec.Inputs = *req.Body.Inputs
	}
	run, err := s.svc.StartRun(ctx, domain.ItemID(req.Id), spec)
	if err != nil {
		return nil, err
	}
	return StartItemRun201JSONResponse(StartedRun{RunId: string(run)}), nil
}

// MergeItem starts the merge run of the branch of an item that waits for a merge, under the author of the request.
func (s *Server) MergeItem(ctx context.Context, req MergeItemRequestObject) (MergeItemResponseObject, error) {
	author := ""
	if r, _ := ctx.Value(requestKey{}).(*http.Request); r != nil {
		author = s.requestAuthor(r)
	}
	v, err := s.svc.StartMerge(ctx, domain.ItemID(req.Id), author, author != "")
	if err != nil {
		return nil, err
	}
	return MergeItem201JSONResponse(StartedRun{RunId: string(v.Run.ID)}), nil
}

// StartRun starts a run for the order of a client and links it to its item. Only the client token opens it.
func (s *Server) StartRun(ctx context.Context, req StartRunRequestObject) (StartRunResponseObject, error) {
	r, _ := ctx.Value(requestKey{}).(*http.Request)
	if r == nil || s.ClientAuth == nil {
		return nil, &clientTokenError{}
	}
	token, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	if !ok || !s.ClientAuth.Valid(token) {
		return nil, &clientTokenError{}
	}
	if req.Body == nil || req.Body.Project == "" || req.Body.Workflow == "" {
		return nil, &invalidBodyError{}
	}
	b := req.Body
	order := application.RunOrder{Project: b.Project, Workflow: b.Workflow, Item: domain.ItemID(deref(b.Item)), Requester: deref(b.Requester)}
	if b.Inputs != nil {
		order.Inputs = *b.Inputs
	}
	started, err := s.svc.StartRunFor(ctx, order)
	if err != nil {
		return nil, err
	}
	// requester is declarative: the order gives it and nothing authenticates it. The inputs stay out, they may hold secrets.
	s.log.InfoContext(ctx, "run started", "run", string(started.Run.ID), "item", string(started.Item), "project", order.Project,
		"workflow", order.Workflow, "remote", r.RemoteAddr, "requester", order.Requester)
	return StartRun201JSONResponse(RunStart{Run: started.Run.Document, Item: string(started.Item), ItemCreated: started.ItemCreated}), nil
}

// CancelRun asks the operator to cancel a run and logs the run with the address of the connection, never X-Forwarded-For.
func (s *Server) CancelRun(ctx context.Context, req CancelRunRequestObject) (CancelRunResponseObject, error) {
	if err := s.svc.CancelRun(ctx, domain.RunID(req.Id)); err != nil {
		return nil, err
	}
	remote := ""
	if r, _ := ctx.Value(requestKey{}).(*http.Request); r != nil {
		remote = r.RemoteAddr
	}
	s.log.InfoContext(ctx, "run cancellation requested", "run", req.Id, "remote", remote)
	return CancelRun202Response{}, nil
}

func (s *Server) ListRequests(ctx context.Context, req ListRequestsRequestObject) (ListRequestsResponseObject, error) {
	var state domain.RequestState
	if st := req.Params.State; st != nil {
		state = domain.RequestState(*st)
	}
	list, err := s.svc.ListRequests(ctx, state, domain.ItemID(deref(req.Params.Item)))
	if err != nil {
		return nil, err
	}
	out := make([]Request, 0, len(list))
	for _, q := range list {
		out = append(out, s.requestOf(q))
	}
	return ListRequests200JSONResponse(RequestList{Requests: out}), nil
}

func (s *Server) GetRequest(ctx context.Context, req GetRequestRequestObject) (GetRequestResponseObject, error) {
	q, err := s.svc.GetRequest(ctx, domain.RequestID(req.Id))
	if err != nil {
		return nil, err
	}
	return GetRequest200JSONResponse(s.requestOf(q)), nil
}

func (s *Server) AnswerRequest(ctx context.Context, req AnswerRequestRequestObject) (AnswerRequestResponseObject, error) {
	if req.Body == nil {
		return nil, &invalidBodyError{}
	}
	id := domain.RequestID(req.Id)
	if err := s.svc.Answer(ctx, id, req.Body.Answer); err != nil {
		return nil, err
	}
	q, err := s.svc.GetRequest(ctx, id)
	if err != nil {
		return nil, err
	}
	return AnswerRequest202JSONResponse(s.requestOf(q)), nil
}

func (s *Server) GetRunConversation(ctx context.Context, req GetRunConversationRequestObject) (GetRunConversationResponseObject, error) {
	entries, err := s.svc.Conversation(ctx, domain.RunID(req.Id))
	if err != nil {
		return nil, err
	}
	out := make([]ConversationEntry, 0, len(entries))
	for _, e := range entries {
		entry := ConversationEntry{Kind: ConversationEntryKind(e.Kind), Request: string(e.Request), Text: e.Text}
		if !e.At.IsZero() {
			at := e.At
			entry.At = &at
		}
		if e.Kind == application.QuestionEntry {
			options := append([]string{}, e.Options...)
			entry.Options = &options
		}
		out = append(out, entry)
	}
	return GetRunConversation200JSONResponse(Conversation{Entries: out}), nil
}

func (s *Server) ResumeRequest(ctx context.Context, req ResumeRequestRequestObject) (ResumeRequestResponseObject, error) {
	if err := s.svc.Resume(ctx, domain.RequestID(req.Id)); err != nil {
		return nil, err
	}
	return ResumeRequest202Response{}, nil
}

func (s *Server) PostRunRequest(ctx context.Context, req PostRunRequestRequestObject) (PostRunRequestResponseObject, error) {
	if err := s.authenticate(ctx, req.Id); err != nil {
		return nil, err
	}
	if req.Body == nil || req.Body.RunId != req.Id {
		return nil, &invalidBodyError{}
	}
	b := req.Body
	root, err := s.root(ctx, req.Id)
	if err != nil {
		return nil, err
	}
	cmd := application.DepositCommand{
		Run: root, QuestionID: deref(b.QuestionId), Kind: domain.RequestKind(b.Kind), Question: b.Question,
		Recommended: deref(b.Recommended), ResumeStep: b.ResumeStep,
	}
	if b.Options != nil {
		cmd.Options = *b.Options
	}
	if cmd.QuestionID == "" {
		cmd.QuestionID = cmd.ResumeStep // the same default as the ask operation of the plugin
	}
	q, created, err := s.svc.Deposit(ctx, cmd)
	if err != nil {
		return nil, err
	}
	if !created {
		return PostRunRequest200JSONResponse(s.requestOf(q)), nil
	}
	return PostRunRequest201JSONResponse(s.requestOf(q)), nil
}

// maxStateBody bounds a state file: about 2 KB for a few steps and 280 KB for 500, so 8 MiB is far above any real run.
const maxStateBody = 8 << 20

func (s *Server) PutRunState(ctx context.Context, req PutRunStateRequestObject) (PutRunStateResponseObject, error) {
	if err := s.authenticate(ctx, req.Id); err != nil {
		return nil, err
	}
	if req.Body == nil {
		return nil, &invalidBodyError{}
	}
	data, err := io.ReadAll(io.LimitReader(req.Body, maxStateBody+1))
	if err != nil || len(data) == 0 || len(data) > maxStateBody {
		return nil, &invalidBodyError{}
	}
	root, err := s.root(ctx, req.Id)
	if err != nil {
		return nil, err
	}
	if err := s.svc.PutState(ctx, root, data); err != nil {
		return nil, err
	}
	return PutRunState204Response{}, nil
}

func (s *Server) GetRunState(ctx context.Context, req GetRunStateRequestObject) (GetRunStateResponseObject, error) {
	if err := s.authenticate(ctx, req.Id); err != nil {
		return nil, err
	}
	root, err := s.root(ctx, req.Id)
	if err != nil {
		return nil, err
	}
	data, err := s.svc.StateOf(ctx, root)
	if err != nil {
		return nil, err
	}
	return GetRunState200ApplicationoctetStreamResponse{Body: bytes.NewReader(data), ContentLength: int64(len(data))}, nil
}

func (s *Server) PostRunUsage(ctx context.Context, req PostRunUsageRequestObject) (PostRunUsageResponseObject, error) {
	if err := s.authenticate(ctx, req.Id); err != nil {
		return nil, err
	}
	if req.Body == nil {
		return nil, &invalidBodyError{}
	}
	b := req.Body
	u := RunUsage{Step: b.Step, Provider: deref(b.Provider), Model: deref(b.Model), TotalTokens: b.TotalTokens, InputTokens: derefInt(b.InputTokens), OutputTokens: derefInt(b.OutputTokens)}
	found, err := s.relay.Usage(ctx, req.Id, u)
	if err != nil {
		return nil, err
	}
	if !found {
		return nil, &runNotFoundError{}
	}
	return PostRunUsage204Response{}, nil
}

// GetEstimate returns the median cost of the last runs of a workflow on a project. A failing cost source falls to fail,
// which logs the cause and answers 500 internal_error.
func (s *Server) GetEstimate(ctx context.Context, req GetEstimateRequestObject) (GetEstimateResponseObject, error) {
	if req.Params.Project == "" || req.Params.Workflow == "" {
		return GetEstimate400ApplicationProblemPlusJSONResponse(missingParameter()), nil
	}
	e, err := s.svc.Estimate(ctx, req.Params.Project, req.Params.Workflow)
	if err != nil {
		return nil, err
	}
	out := Estimate{Runs: e.Runs}
	if e.Median != nil {
		out.Median = &struct {
			Tokens      int64 `json:"tokens"`
			TotalMicros int64 `json:"totalMicros"`
		}{Tokens: e.Median.Tokens, TotalMicros: e.Median.TotalMicros}
	}
	return GetEstimate200JSONResponse(out), nil
}

func missingParameter() Problem {
	return problem(http.StatusBadRequest, "missing-parameter", "Missing parameter", ProblemCodeMissingParameter,
		"Give the project and the workflow of the estimate.")
}

type invalidBodyError struct{}

func (*invalidBodyError) Error() string {
	return "The request body is missing or does not match the contract."
}

type clientTokenError struct{}

func (*clientTokenError) Error() string { return "The client token is missing or wrong." }

type runNotFoundError struct{}

func (*runNotFoundError) Error() string { return "No run has this identifier." }

// fail turns an error into the problem the contract describes. Errors that no case knows are logged with their cause and
// answered without any internal detail. A known error the server answers with a 5xx (an operator that refused or did not
// answer) is logged too: the answer keeps the cause out, so the log is the only place left to read it.
func (s *Server) fail(w http.ResponseWriter, r *http.Request, err error) {
	if p, ok := problemFor(err); ok {
		if p.Status >= http.StatusInternalServerError {
			s.log.WarnContext(r.Context(), "request answered with a server error", "method", r.Method, "path", r.URL.Path, "code", p.Code, "error", err, "cause", rootCause(err))
		}
		writeProblem(w, p)
		return
	}
	s.log.ErrorContext(r.Context(), "request failed", "method", r.Method, "path", r.URL.Path, "error", err, "cause", rootCause(err))
	writeProblem(w, problem(http.StatusInternalServerError, "internal-error", "Internal error", ProblemCodeInternalError,
		"The server could not process the request. Retry in a few moments; if it keeps failing, check the server logs."))
}

// withRefusal gives the problem what the operator said of its refusal, when the cause carries its error document: the person
// who starts the run reads why, and what to do.
func withRefusal(p *Problem, err error) {
	var refused application.OperatorRefusal
	if !errors.As(err, &refused) {
		return
	}
	code, title, hint := refused.Refusal()
	if title == "" {
		return
	}
	p.Refusal = &struct {
		Code  string `json:"code"`
		Hint  string `json:"hint"`
		Title string `json:"title"`
	}{Code: code, Hint: hint, Title: title}
}

// budgetStop maps a start or a resumption the operator refused for the budget of the project: 409 budget_exhausted when
// the cap is reached, 503 budget_unreadable when the spend cannot be read. Both carry the refusal.
func budgetStop(err error) (Problem, bool) {
	var refused application.OperatorRefusal
	if !errors.As(err, &refused) {
		return Problem{}, false
	}
	var p Problem
	switch code, _, _ := refused.Refusal(); code {
	case "budget_exhausted":
		p = problem(http.StatusConflict, "budget-exhausted", "Cap reached", ProblemCodeBudgetExhausted,
			"The project reached its cap for the month. The refusal gives the cap, the spend and where to raise it.")
	case "budget_unreadable":
		p = problem(http.StatusServiceUnavailable, "budget-unreadable", "Spend unreadable", ProblemCodeBudgetUnreadable,
			"The operator cannot read the spend of this project. The refusal gives the reason and the next step.")
	default:
		return Problem{}, false
	}
	withRefusal(&p, err)
	return p, true
}

func problemFor(err error) (Problem, bool) {
	if p, ok := boardProblem(err); ok {
		return p, true
	}
	if prep := (*preparationError)(nil); errors.As(err, &prep) {
		return preparationProblem(prep.err), true
	}
	if pr := (*pullRequestError)(nil); errors.As(err, &pr) {
		return pullRequestProblem(pr.err), true
	}
	var (
		unauthorized *unauthorizedError
		noClient     *clientTokenError
		ambiguous    *application.ItemAmbiguousError
		mismatch     *application.ItemMismatchError
		badBody      *invalidBodyError
		noRun        *runNotFoundError
		opNoRun      *application.RunNotFoundError
		finished     *application.RunFinishedError
		opDown       *application.OperatorUnreachableError
		active       *application.RunActiveError
		unread       *application.RunStateUnreadError
		noState      *application.StateNotFoundError
		notStarted   *application.StartFailedError
		notLinked    *application.RunNotLinkedError
		noItem       *application.ItemNotFoundError
		noForgeRepo  *application.NoForgeRepositoryError
		noRequest    *application.RequestNotFoundError
		noRunItem    *application.RunHasNoItemError
		resume       *application.ResumeFailedError
		unanswered   *application.NotAnsweredError
		badType      *domain.UnknownItemTypeError
		badPriority  *domain.UnknownPriorityError
		badItem      *domain.InvalidItemError
		selfLink     *domain.SelfLinkError
		forbidden    *domain.AgentTypeForbiddenError
		capped       *domain.AgentCapReachedError
		human        *domain.HumanOnlyError
		backlog      *domain.NotInBacklogError
		noChange     *domain.MissingChangeError
		badChange    *domain.InvalidChangeError
		answered     *domain.AlreadyAnsweredError
		badKind      *domain.UnknownRequestKindError
		badRequest   *domain.InvalidRequestError
		badWebhook   *application.InvalidWebhookError
		projectSet   *domain.ProjectAlreadySetError
		closed       *domain.ItemClosedError
		budget       *application.BudgetRefusedError
		nothing      *application.NothingToMergeError
		forgeDown    *application.ForgeUnavailableError
		untyped      *domain.UntypedChangeNameError
		noReview     *application.ReviewNotFoundError
		badReview    *domain.InvalidReviewRecordError
		badWaiver    *domain.InvalidWaiverError
		noWaiverItem *application.WaiverChangeMissingError
		reserved     *application.ReservedInputError
		tooling      *application.ToolingChangedError
		notAcceptor  *application.NotAnAcceptorError
		noAuthor     *application.AuthorMissingError
	)
	switch {
	case errors.As(err, &budget):
		return budgetProblem(budget), true
	case errors.As(err, &unauthorized):
		return problem(401, "unauthorized", "Unauthorized", ProblemCodeUnauthorized, "The identity of the caller is missing or does not belong to this run. Send the identity of the operator for the run, or the token of the run, in an Authorization: Bearer header."), true
	case errors.As(err, &noClient):
		return problem(401, "unauthorized", ClientTokenTitle, ProblemCodeUnauthorized, ClientTokenDetail), true
	case errors.As(err, &ambiguous):
		p := problem(409, "item-ambiguous", "Several items match", ProblemCodeItemAmbiguous, "Several items of the project carry this change. Name the item of the run in item.")
		ids := make([]string, len(ambiguous.Items))
		for k, id := range ambiguous.Items {
			ids[k] = string(id)
		}
		p.Items = &ids
		return p, true
	case errors.As(err, &mismatch):
		return problem(409, "item-mismatch", "Item of another project or change", ProblemCodeItemMismatch, "The item belongs to another project or another change than the run. Name another item, or none."), true
	case errors.As(err, &badWebhook):
		return problem(401, "invalid-webhook", "Invalid webhook", ProblemCodeInvalidWebhook, "The signature of the delivery is missing or wrong. Check the secret of the webhook on the forge."), true
	case errors.As(err, &badBody):
		return invalidBody(), true
	case errors.As(err, &noRun):
		return problem(404, "run-not-found", "Run not found", ProblemCodeRunNotFound, "No run has this identifier."), true
	case errors.As(err, &opNoRun):
		return problem(404, "run-not-found", "Run not found", ProblemCodeRunNotFound, "The operator does not list this run. Check the run on its page."), true
	case errors.As(err, &finished):
		return problem(409, "run-finished", "Run already ended", ProblemCodeRunFinished, "The run ended before the cancellation. Nothing was stopped."), true
	case errors.As(err, &active):
		return problem(409, "run-active", "Run still active", ProblemCodeRunActive, "A run of this item is still active. Wait for its end, or cancel it from its page."), true
	case errors.As(err, &tooling):
		p := problem(409, "tooling-changed", "Tooling changed", ProblemCodeToolingChanged, "The branch changes tooling paths of the factory, listed in paths, so the factory does not verify it. No run was started. Take these paths out of the branch, or merge it by hand on the forge.")
		paths := slices.Clone(tooling.Paths)
		p.Paths = &paths
		return p, true
	case errors.As(err, &notAcceptor):
		return problem(403, "not-an-acceptor", "Not an acceptor", ProblemCodeNotAnAcceptor, "The author of the request is not an acceptor of this gated project. No run was started. Ask an acceptor listed in NEXUS_DASHBOARD_ACCEPTORS to post the merge."), true
	case errors.As(err, &noAuthor):
		return problem(403, "sign-in-required", "Sign-in required", ProblemCodeSignInRequired, "The merge of an item of a gated project needs an author. No run was started. Sign in through the Forgejo sign-in, or open the dashboard on localhost, then post the merge again."), true
	case errors.As(err, &nothing):
		return problem(409, "nothing-to-merge", "Nothing to merge", ProblemCodeNothingToMerge, "No branch of this item waits for a merge, or the forge does not list it. No run was started. Check the progress of the change on its card."), true
	case errors.As(err, &forgeDown):
		return problem(502, "forge-unavailable", "Forge unavailable", ProblemCodeForgeUnavailable, "The forge could not be read. No run was started. Try again in a moment."), true
	case errors.As(err, &unread):
		return problem(502, "operator-unreachable", "Operator unreachable", ProblemCodeOperatorUnreachable, "The operator did not answer. No run was started. Try again in a moment."), true
	case errors.As(err, &opDown):
		return problem(502, "operator-unreachable", "Operator unreachable", ProblemCodeOperatorUnreachable, "The operator did not answer. Nothing was stopped. Try again in a moment."), true
	case errors.As(err, &notStarted), errors.As(err, &notLinked):
		if p, ok := budgetStop(err); ok {
			return p, true
		}
		p := problem(502, "run-not-started", "Run not started", ProblemCodeRunNotStarted, "The operator did not start the run, or the run could not be attached to the item and was cancelled. Check the project and the workflow, then start it again.")
		withRefusal(&p, err)
		if notLinked != nil && notLinked.Run != "" {
			run := string(notLinked.Run)
			p.Run = &run
		}
		return p, true
	case errors.As(err, &noState):
		return problem(404, "state-not-found", "State file not found", ProblemCodeStateNotFound, "The control plane has no state file for this run yet. Retry in a moment: nexus-collector sends it when awf stops."), true
	case errors.As(err, &noItem):
		return problem(404, "item-not-found", "Item not found", ProblemCodeItemNotFound, "No item has this identifier. List the items with GET /items."), true
	case errors.As(err, &noRunItem):
		return problem(404, "item-not-found", "No item for this run", ProblemCodeItemNotFound, "No item is attached to this run. Start the run from an item, or name the item in the request."), true
	case errors.As(err, &noRequest):
		return problem(404, "request-not-found", "Request not found", ProblemCodeRequestNotFound, "No request has this identifier. List the requests with GET /requests."), true
	case errors.As(err, &badType):
		return problem(400, "invalid-item", "Invalid item", ProblemCodeInvalidItem, "The item type is unknown. Use Epic, Task, Sub-task, Bug or Spike."), true
	case errors.As(err, &badPriority):
		return problem(400, "invalid-item", "Invalid item", ProblemCodeInvalidItem, "The priority is unknown. Use P0, P1, P2 or P3."), true
	case errors.As(err, &badItem):
		if badItem.Field == "project" {
			return problem(400, "invalid-item", "Invalid item", ProblemCodeInvalidItem, "The project is empty. Give the name of the project, for example susan."), true
		}
		return problem(400, "invalid-item", "Invalid item", ProblemCodeInvalidItem, "The item lacks a title. Give it one."), true
	case errors.As(err, &projectSet):
		return problem(409, "project-already-set", "Project already set", ProblemCodeProjectAlreadySet, "The item has a project already, and keeps it. Only an item without project gets one."), true
	case errors.As(err, &closed):
		return problem(409, "item-closed", "Item already closed", ProblemCodeItemClosed, "The item is closed already. Nothing changed."), true
	case errors.As(err, &selfLink):
		return problem(400, "invalid-item", "Invalid item", ProblemCodeInvalidItem, "An item cannot be its own parent or its own blocker."), true
	case errors.As(err, &forbidden):
		return problem(403, "agent-type-forbidden", "Type not allowed for an agent", ProblemCodeAgentTypeForbidden, "An agent can create a Bug or a Spike only. Ask a person to create other items."), true
	case errors.As(err, &capped):
		p := problem(403, "agent-cap-reached", "Agent ticket cap reached", ProblemCodeAgentCapReached, "The agents reached the cap of tickets they may create. Ask a person to create the item.")
		p.Cap = &capped.Cap
		return p, true
	case errors.As(err, &human):
		return problem(403, "human-only", "Only a person can do this", ProblemCodeHumanOnly, "Confirming an item is a person's act. An agent cannot do it."), true
	case errors.As(err, &backlog):
		return problem(409, "not-in-backlog", "Item not in the backlog", ProblemCodeNotInBacklog, "Only an item in the backlog can be confirmed. This one has moved on."), true
	case errors.As(err, &noChange):
		return problem(422, "change-missing", "No change to validate", ProblemCodeChangeMissing, "The item names no change. Link a change to the item, then confirm it."), true
	case errors.As(err, &badWaiver):
		p := problem(400, "invalid-waiver", "Invalid waiver", ProblemCodeInvalidWaiver, "A field of the waiver breaks its rules: the gate is in kebab-case, the reason and the author hold text on one line, and the duration is 1 to 30 days. Fix the field named in field, then record the waiver again.")
		p.Field = &badWaiver.Field
		return p, true
	case errors.As(err, &noWaiverItem):
		return problem(422, "change-missing", "No change to waive", ProblemCodeChangeMissing, "The item names no change or no project. Link a change and a project to the item, then record the waiver."), true
	case errors.As(err, &reserved):
		return problem(400, "reserved-input", "Reserved input name", ProblemCodeReservedInput, "An input name starts with nexus., which only the dashboard sets. No run was started. Remove that input, then start the run again; record a waiver from the change page."), true
	case errors.As(err, &noReview):
		return problem(404, "review-not-found", "No review yet", ProblemCodeReviewNotFound, "The change of the item has no EGM review record. Run the review of the change, then open this page again."), true
	case errors.As(err, &badReview):
		return problem(422, "review-unreadable", "Unreadable review", ProblemCodeReviewUnreadable, "The EGM review record of the change is not a JSON object with a findings array. Open egm-review.json on the drafting branch, or run the review again."), true
	case errors.As(err, &untyped):
		return problem(422, "change-name-untyped", "Change name without a type", ProblemCodeChangeNameUntyped, "The change name has no type prefix, and pack openspec-tdd refuses to draft it. No run was started. Capture the idea again with a name that starts with build-, chore-, ci-, docs-, feat-, fix-, perf-, refactor-, revert-, spike-, style- or test-, for example feat-export-csv."), true
	case errors.As(err, &noForgeRepo):
		return problem(422, "no-forge-repository", "No forge repository", ProblemCodeNoForgeRepository, "The project of the item has no repository on the forge of the cluster, or the branch the dashboard validates on (main by default) is missing there, so its change cannot be validated. Give the item a project that is a repository of the forge, owner/name."), true
	case errors.As(err, &badChange):
		return problem(422, "change-not-valid", "Change not valid", ProblemCodeChangeNotValid, "The change does not pass openspec validate --strict. Fix it in the repository, then confirm the item again."), true
	case errors.As(err, &answered):
		return problem(409, "request-already-answered", "Request already answered", ProblemCodeRequestAlreadyAnswered, "The request already has an answer, and the first one stands."), true
	case errors.As(err, &unanswered):
		return problem(409, "request-not-answered", "Request not answered", ProblemCodeRequestNotAnswered, "The request has no answer yet. Answer it first."), true
	case errors.As(err, &resume):
		if p, ok := budgetStop(err); ok {
			return p, true
		}
		p := problem(502, "resume-failed", "Run not resumed", ProblemCodeResumeFailed, "The answer is recorded but the run was not resumed. Retry with POST /requests/{id}/resumption.")
		withRefusal(&p, err)
		return p, true
	case errors.As(err, &badKind):
		return problem(400, "invalid-ask", "Invalid request", ProblemCodeInvalidAsk, "The request kind is unknown. Use decision, validation or failure-triage."), true
	case errors.As(err, &badRequest):
		if badRequest.Field == "answer" {
			return problem(400, "invalid-request", "Empty answer", ProblemCodeInvalidRequest, "The answer is empty. Give the answer as text."), true
		}
		return problem(400, "invalid-ask", "Invalid request", ProblemCodeInvalidAsk, "The request is incomplete. It needs a question, a kind and the step where the run resumes."), true
	}
	return Problem{}, false
}

func (s *Server) itemOf(v application.ItemView) Item {
	i := v.Item
	c := i.Creator()
	out := Item{
		Id: string(i.ID()), Type: ItemType(i.Type()), Title: i.Title(), Priority: Priority(i.Priority()),
		Creator: Creator{Kind: CreatorKind(c.Kind), Name: c.Name}, Status: ItemStatus(v.Status), Blocked: v.Blocked, StoppedForBudget: v.StoppedForBudget, Gated: v.Gated,
		Description: optional(i.Description()), Parent: optional(string(i.Parent())), Change: optional(i.Change()), ExternalRef: optional(i.ExternalRef()),
		Project: optional(i.Project()), Runs: make([]string, len(v.Runs)), CloseReason: optional(i.CloseReason()),
		Client: optional(v.Client), Repository: optional(v.Repository),
	}
	if v.Milestone != nil {
		m := milestoneOf(*v.Milestone)
		out.Milestone = &m
	}
	if i.Closed() {
		at := i.ClosedAt()
		out.ClosedAt = &at
	}
	for k, run := range v.Runs {
		out.Runs[k] = string(run)
	}
	if b := i.BlockedBy(); len(b) > 0 {
		ids := make([]string, len(b))
		for k, id := range b {
			ids[k] = string(id)
		}
		out.BlockedBy = &ids
	}
	if v.Progress != nil {
		out.Progress = progressOf(*v.Progress)
	}
	if b := v.Branch; b != nil {
		out.BuildBranch = &BuildBranch{Name: b.Name, DefaultBranch: b.DefaultBranch, Ahead: b.Ahead}
		if b.PullRequest > 0 {
			out.BuildBranch.PullRequest = &b.PullRequest
		}
	}
	if m := v.LastMerge; m != nil {
		out.LastMerge = &LastMerge{Branch: m.Branch, Run: string(m.Run), Commit: optional(m.Commit)}
		if v.LastMergeAfter != "" {
			a := LastMergeAfter(v.LastMergeAfter)
			out.LastMerge.After = &a
		}
		if m.Outcome != "" {
			o := LastMergeOutcome(m.Outcome)
			out.LastMerge.Outcome = &o
		}
		if m.Outcome == domain.MergeForgeRefused && m.ForgeStatus != 0 {
			out.LastMerge.ForgeStatus = &m.ForgeStatus
		}
	}
	return out
}

// progressOf maps a progress to the contract: every field but known and reason is null when the progress is not known.
func progressOf(p application.ChangeProgress) *ChangeProgress {
	if !p.Known {
		reason := ChangeProgressReason(p.Reason)
		return &ChangeProgress{Reason: &reason}
	}
	accepted, archived := Place(p.Accepted), Place(p.Archived)
	out := &ChangeProgress{
		Known: true, DraftingBranch: &p.DraftingBranch, Accepted: &accepted, Archived: &archived,
		DraftingBranchUrl: optional(p.DraftingBranchURL), ChangeBranch: optional(p.ChangeBranch), ChangeBranchUrl: optional(p.ChangeBranchURL),
	}
	if p.Tasks != nil {
		out.Tasks = &struct {
			Done  int `json:"done"`
			Total int `json:"total"`
		}{Done: p.Tasks.Done, Total: p.Tasks.Total}
	}
	if r := p.Review; r != nil {
		out.Review = &struct {
			Blocking    int     `json:"blocking"`
			Nitpick     int     `json:"nitpick"`
			NonBlocking int     `json:"nonBlocking"`
			Status      *string `json:"status"`
		}{Blocking: r.Blocking, Nitpick: r.Nitpick, NonBlocking: r.NonBlocking, Status: optional(p.ReviewStatus)}
	}
	return out
}

func (s *Server) requestOf(q *domain.Request) Request {
	out := Request{
		Id: string(q.ID()), Item: string(q.Item()), Run: string(q.Run()), Kind: RequestKind(q.Kind()), Question: q.Question(),
		ResumeStep: q.ResumeStep(), Sequence: q.Sequence(), State: RequestState(q.State()), Deadline: q.Deadline(),
		Recommended: optional(q.Recommended()), Response: optional(q.Response()),
	}
	if o := q.Options(); len(o) > 0 {
		out.Options = &o
	}
	overdue := q.Due(s.svc.Now())
	out.Overdue = &overdue
	return out
}

func optional(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

func derefInt(n *int) int {
	if n == nil {
		return 0
	}
	return *n
}

func rootCause(err error) error {
	for {
		next := errors.Unwrap(err)
		if next == nil {
			return err
		}
		err = next
	}
}

func invalidBody() Problem {
	return problem(http.StatusBadRequest, "invalid-request", "Invalid request", ProblemCodeInvalidRequest,
		"The request body is missing or does not match the contract of this operation.")
}

func problem(status int, slug, title string, code ProblemCode, detail string) Problem {
	return Problem{Type: ProblemBase + slug, Title: title, Status: status, Code: code, Detail: &detail}
}

func writeProblem(w http.ResponseWriter, p Problem) {
	w.Header().Set("Content-Type", "application/problem+json")
	w.WriteHeader(p.Status)
	_ = json.NewEncoder(w).Encode(p) // the client may have gone; there is nothing left to tell it
}

func asError[T error](err error, target *T) bool { return errors.As(err, target) }

// requestAuthor is the author of a request (rule Author of a remark): the trimmed X-Auth-Request-Preferred-Username
// when the sign-in is on, otherwise local on a loopback host, reached from a loopback address when the sign-in is on,
// otherwise "" (no author).
func (s *Server) requestAuthor(r *http.Request) string {
	sso := s.svc.Settings.SSO
	if name := strings.TrimSpace(r.Header.Get("X-Auth-Request-Preferred-Username")); sso && name != "" {
		return name
	}
	if !loopback(r.Host) || (sso && !loopback(r.RemoteAddr)) {
		return ""
	}
	return "local"
}

// loopback reports whether the host of addr, with or without a port, is localhost, a name under .localhost or a
// loopback address.
func loopback(addr string) bool {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		host = addr // no port
	}
	host = strings.ToLower(strings.Trim(host, "[]"))
	if host == "localhost" || strings.HasSuffix(host, ".localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}
