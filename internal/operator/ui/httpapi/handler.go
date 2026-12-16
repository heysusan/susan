// Package httpapi is the HTTP interface of the operator: it submits, lists, follows and cancels runs and reads the token
// consumption, in the shapes of the susan contract (docs/susan.md).
package httpapi

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/gplanchat/susan/internal/operator/application"
	"github.com/gplanchat/susan/internal/operator/domain"
)

// Operator is what the interface asks of the application.
type Operator interface {
	Request(ctx context.Context, req application.RequestRun) (application.View, error)
	Cancel(ctx context.Context, id domain.RunID) (application.View, error)
	Get(ctx context.Context, id domain.RunID) (application.Detail, error)
	List(ctx context.Context, f application.ListFilter) ([]application.Detail, error)
	Consumption(ctx context.Context, q domain.UsageQuery) ([]domain.Bucket, error)
	CheckStack(ctx context.Context, project domain.ProjectID, stack domain.Stack) (application.StackReport, error)
	Budget(ctx context.Context, project domain.ProjectID) (application.BudgetView, error)
	Budgets(ctx context.Context) ([]application.BudgetEntry, error)
	SetCaps(ctx context.Context, project domain.ProjectID, caps domain.Caps, author string) (application.BudgetView, error)
}

// Guard decides whether a request may go on. The security change defines who may do what; here the caller only
// needs to be known.
type Guard interface{ Allow(r *http.Request) error }

// Options sets the clock, the interval at which a followed run is read, and the log. All have a default.
type Options struct {
	Clock func() time.Time
	Poll  time.Duration
	Log   *slog.Logger
	// Projects prepares the projects; Admin guards its routes, apart from the runs. Without Admin the routes are off.
	Projects ProjectPreparer
	Admin    Guard
	// ProjectList lists the projects of the operator under the token of the runs. Without it the route is off.
	ProjectList application.ProjectSource
	// ModelCredential sets and describes the key of the model of the cluster, under the Admin guard. Without either, the
	// routes are off.
	ModelCredential ModelCredentialKeeper
	// Merges opens, reads and merges the merge requests of the projects. Without its forge the routes answer
	// forge_unavailable.
	Merges *application.Service
	// GateProjects are the projects whose default branch only the gate account merges into; the project list marks
	// them gated.
	GateProjects []domain.ProjectID
}

const maxBody = 1 << 20

type handler struct {
	op    Operator
	guard Guard
	opts  Options
}

func NewHandler(op Operator, guard Guard, opts Options) http.Handler {
	if opts.Clock == nil {
		opts.Clock = time.Now
	}
	if opts.Poll <= 0 {
		opts.Poll = time.Second
	}
	if opts.Log == nil {
		opts.Log = slog.New(slog.DiscardHandler)
	}
	h := &handler{op: op, guard: guard, opts: opts}
	mux := http.NewServeMux()
	mux.HandleFunc("POST /v1/runs", h.submit)
	mux.HandleFunc("GET /v1/runs", h.list)
	mux.HandleFunc("GET /v1/runs/{id}", h.get)
	mux.HandleFunc("POST /v1/runs/{id}/cancel", h.cancel)
	mux.HandleFunc("GET /v1/runs/{id}/events", h.events)
	mux.HandleFunc("GET /v1/usage", h.usage)
	mux.HandleFunc("POST /v1/stacks/check", h.checkStack)
	mux.HandleFunc("GET /v1/projects", h.listProjects)
	mux.HandleFunc("GET /v1/budgets", h.budgets)
	mux.HandleFunc("GET /v1/projects/{name}/budget", h.budget)
	mux.HandleFunc("PUT /v1/projects/{name}/budget", h.setCaps)
	mux.HandleFunc("GET /v1/projects/{name}/merge-requests/state", h.mergeState)
	mux.HandleFunc("POST /v1/projects/{name}/merge-requests", h.openMergeRequest)
	mux.HandleFunc("POST /v1/projects/{name}/merge-requests/{number}/merge", h.mergeAt)
	root := http.NewServeMux()
	root.Handle("POST /v1/projects", http.HandlerFunc(h.prepare))
	root.Handle("POST /v1/projects/{name}/credentials", http.HandlerFunc(h.rotate))
	root.Handle("POST /v1/repositories/{owner}/{repo}/project", http.HandlerFunc(h.prepareRepository))
	root.Handle("POST /v1/repositories/{owner}/{repo}/preparation", http.HandlerFunc(h.prepareFiles))
	root.Handle("POST /v1/repositories/{owner}/{repo}/pulls", http.HandlerFunc(h.openPullRequest))
	root.Handle("GET /v1/model-credential", http.HandlerFunc(h.modelCredential))
	root.Handle("PUT /v1/model-credential", http.HandlerFunc(h.modelCredential))
	root.Handle("/", h.guarded(mux))
	return root
}

func (h *handler) guarded(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		if err := h.guard.Allow(r); err != nil {
			h.fail(w, err)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// UnauthorizedError is what a Guard returns for a request it refuses. The token is never in it.
type UnauthorizedError struct{}

func (*UnauthorizedError) Error() string { return "The request carries no valid access token." }

type bearer struct{ sum [sha256.Size]byte }

// BearerToken accepts the requests that carry "Authorization: Bearer <token>". The comparison runs on digests, in constant
// time, so that neither the content nor the length of the token leaks.
func BearerToken(token string) Guard { return &bearer{sum: sha256.Sum256([]byte(token))} }

func (b *bearer) Allow(r *http.Request) error {
	presented, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	sum := sha256.Sum256([]byte(presented))
	if !ok || subtle.ConstantTimeCompare(sum[:], b.sum[:]) != 1 {
		return &UnauthorizedError{}
	}
	return nil
}

// --- shapes of the contract ---

type tokensJSON struct {
	Total     uint64 `json:"total"`
	Breakdown any    `json:"breakdown"`
}

type breakdownJSON struct {
	Input  uint64 `json:"input"`
	Output uint64 `json:"output"`
	Cache  uint64 `json:"cache"`
}

func tokens(total, input, output, cache uint64, known bool) tokensJSON {
	if !known {
		return tokensJSON{Total: total, Breakdown: "unknown"}
	}
	return tokensJSON{Total: total, Breakdown: breakdownJSON{Input: input, Output: output, Cache: cache}}
}

type modelUsageJSON struct {
	Model  string     `json:"model"`
	Tokens tokensJSON `json:"tokens"`
}

type runJSON struct {
	ID            string           `json:"id"`
	Project       string           `json:"project"`
	Workflow      string           `json:"workflow"`
	State         string           `json:"state"`
	QueuePosition *int             `json:"queue_position"`
	ExitCode      *int             `json:"exit_code"`
	Inputs        []string         `json:"inputs"`
	CreatedAt     string           `json:"created_at"`
	StartedAt     *string          `json:"started_at"`
	FinishedAt    *string          `json:"finished_at"`
	Usage         tokensJSON       `json:"usage"`
	UsageByModel  []modelUsageJSON `json:"usage_by_model"`
	// Reserved is what the pod of the run requests on the cluster. Null when nothing was recorded (Docker).
	Reserved *reservedJSON `json:"reserved"`
	// Warnings lists what the pod does not carry of the stack of the run. Absent without a stack.
	Warnings []warningJSON `json:"warnings,omitempty"`
	// Failure says why the run failed before awf ran (the clone of its repository). Absent otherwise.
	Failure *failureJSON `json:"failure,omitempty"`
	// LostMessages counts, per emitter, the messages that an emitter declared lost. Absent when the run lost nothing.
	LostMessages map[string]uint64 `json:"lost_messages,omitempty"`
	// Resumes names the suspended run this one takes up, and the step it resumes from. Absent otherwise.
	Resumes *resumedJSON `json:"resumes,omitempty"`
	Push    *pushJSON    `json:"push,omitempty"`
	// Cancellation says why the run was asked to stop. Absent for a run never cancelled.
	Cancellation *cancellationJSON `json:"cancellation,omitempty"`
}

type cancellationJSON struct {
	Cause string `json:"cause"`
}

type reservedJSON struct {
	CPUMillicores int64 `json:"cpu_millicores"`
	MemoryBytes   int64 `json:"memory_bytes"`
}

type resumedJSON struct {
	Run  string `json:"run"`
	From string `json:"from"`
}

// pushJSON is what the workspace did with the branch of the clone.
type pushJSON struct {
	Status  string `json:"status"`
	Branch  string `json:"branch,omitempty"`
	Commit  string `json:"commit,omitempty"`
	Message string `json:"message,omitempty"`
}

// detailJSON is a run read alone: it carries the history of its steps, which the list leaves out to stay small.
type detailJSON struct {
	runJSON
	Steps []stepJSON `json:"steps"`
}

// stepJSON is one execution of a step. The times keep their fraction of a second: a step often lasts less than one.
type stepJSON struct {
	Name       string  `json:"name"`
	Status     string  `json:"status"`
	StartedAt  *string `json:"started_at"`
	FinishedAt *string `json:"finished_at"`
	Output     string  `json:"output,omitempty"`
}

func detailOf(d application.Detail) detailJSON {
	steps := []stepJSON{}
	for _, s := range d.Run.Steps() {
		steps = append(steps, stepJSON{Name: s.Name, Status: string(s.Status), StartedAt: preciseStamp(s.StartedAt), FinishedAt: preciseStamp(s.FinishedAt), Output: s.Output})
	}
	return detailJSON{runJSON: present(d), Steps: steps}
}

func preciseStamp(t time.Time) *string {
	if t.IsZero() {
		return nil
	}
	s := t.UTC().Format(time.RFC3339Nano)
	return &s
}

type failureJSON struct {
	Reason  string `json:"reason"`
	Message string `json:"message"`
}

type warningJSON struct {
	Severity string `json:"severity"`
	Service  string `json:"service,omitempty"`
	Feature  string `json:"feature"`
	Reason   string `json:"reason"`
	Detail   string `json:"detail,omitempty"`
}

func warnings(list []domain.Warning) []warningJSON {
	var out []warningJSON
	for _, w := range list {
		out = append(out, warningJSON{Severity: string(w.Severity), Service: w.Service, Feature: string(w.Feature), Reason: w.Reason, Detail: w.Detail})
	}
	return out
}

func stamp(t time.Time) string { return t.UTC().Format(time.RFC3339) }

func optionalStamp(t time.Time) *string {
	if t.IsZero() {
		return nil
	}
	s := stamp(t)
	return &s
}

func present(d application.Detail) runJSON {
	run := d.Run
	var position *int
	if d.QueuePosition > 0 {
		position = &d.QueuePosition
	}
	inputs := append([]string{}, run.InputNames()...)
	sort.Strings(inputs)
	u := d.Usage
	var lost map[string]uint64
	for emitter, n := range run.Snapshot().LostCount {
		if lost == nil {
			lost = map[string]uint64{}
		}
		lost[string(emitter)] = n
	}
	var failure *failureJSON
	if c := run.Cause(); c != nil {
		failure = &failureJSON{Reason: c.Reason, Message: c.Message}
	}
	var resumes *resumedJSON
	if res, ok := run.Resume(); ok {
		resumes = &resumedJSON{Run: string(res.Predecessor), From: res.From}
	}
	var push *pushJSON
	if p := run.Push(); p != nil {
		push = &pushJSON{Status: string(p.Status), Branch: p.Branch, Commit: p.Commit, Message: p.Message}
	}
	var reserved *reservedJSON
	if res := run.Reserved(); res != nil {
		reserved = &reservedJSON{CPUMillicores: res.CPUMilli, MemoryBytes: res.MemoryBytes}
	}
	var cancellation *cancellationJSON
	if c := run.CancelCause(); c != "" {
		cancellation = &cancellationJSON{Cause: string(c)}
	}
	return runJSON{
		Cancellation: cancellation,
		Reserved:     reserved,
		Push:         push,
		Resumes:      resumes,
		LostMessages: lost, Warnings: warnings(d.Warnings), Failure: failure,
		ID: string(run.ID()), Project: string(run.Project()), Workflow: run.Workflow(), State: string(run.State()),
		QueuePosition: position, ExitCode: run.ExitCode(), Inputs: inputs, CreatedAt: stamp(run.RequestedAt()),
		StartedAt: optionalStamp(run.StartedAt()), FinishedAt: optionalStamp(run.FinishedAt()),
		Usage:        tokens(u.Total, u.Input, u.Output, u.Cache, u.BreakdownKnown),
		UsageByModel: byModel(u.Models),
	}
}

// byModel never returns nil: a run without call carries an empty list.
func byModel(models []domain.ModelUsage) []modelUsageJSON {
	out := make([]modelUsageJSON, 0, len(models))
	for _, m := range models {
		out = append(out, modelUsageJSON{Model: m.Model, Tokens: tokens(m.Total, m.Input, m.Output, m.Cache, m.BreakdownKnown)})
	}
	return out
}

// --- handlers ---

type submission struct {
	Project  string            `json:"project"`
	Workflow string            `json:"workflow"`
	Inputs   map[string]string `json:"inputs"`
	Resume   *resumeJSON       `json:"resume"`
	Stack    *stackJSON        `json:"stack"`
}

// stackJSON is the stack of the project a run needs next to its agent: the Compose files, in merge order, and the repository.
type stackJSON struct {
	Compose    []string          `json:"compose"`
	Files      map[string]string `json:"files"`
	Profiles   []string          `json:"profiles"`
	AllowRoot  []string          `json:"allow_root"`
	Repository struct {
		URL string `json:"url"`
		Ref string `json:"ref"`
	} `json:"repository"`
	Image string `json:"image"` // runtime.image: the image of the agent, derived from nexus-runner
}

// resumeJSON asks for a run that takes up a suspended one: the dashboard sends it when a request is answered.
type resumeJSON struct {
	Predecessor string `json:"predecessor"`
	From        string `json:"from"`
}

func (h *handler) submit(w http.ResponseWriter, r *http.Request) {
	var body submission
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxBody))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&body); err != nil {
		h.fail(w, &badBodyError{})
		return
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		h.fail(w, &badBodyError{})
		return
	}
	req := application.RequestRun{Project: domain.ProjectID(body.Project), Workflow: body.Workflow, Inputs: domain.NewInputs(body.Inputs)}
	if body.Resume != nil {
		req.Resume = &domain.Resume{Predecessor: domain.RunID(body.Resume.Predecessor), From: body.Resume.From}
	}
	if body.Stack != nil {
		req.Stack = &domain.Stack{
			Compose: body.Stack.Compose, Files: body.Stack.Files, Profiles: body.Stack.Profiles, AllowRoot: body.Stack.AllowRoot,
			Repository: domain.Repository{URL: body.Stack.Repository.URL, Ref: body.Stack.Repository.Ref}, Image: body.Stack.Image,
		}
	}
	view, err := h.op.Request(r.Context(), req)
	if err != nil {
		h.fail(w, err)
		return
	}
	h.write(w, http.StatusCreated, present(application.Detail{View: view, Usage: application.RunUsage{BreakdownKnown: true}}))
}

func (h *handler) list(w http.ResponseWriter, r *http.Request) {
	filter := application.ListFilter{Project: domain.ProjectID(r.URL.Query().Get("project"))}
	if state := r.URL.Query().Get("state"); state != "" {
		if !knownState(state) {
			h.fail(w, &badQueryError{Field: "state"})
			return
		}
		filter.State = domain.State(state)
	}
	details, err := h.op.List(r.Context(), filter)
	if err != nil {
		h.fail(w, err)
		return
	}
	runs := make([]runJSON, 0, len(details))
	for _, d := range details {
		runs = append(runs, present(d))
	}
	h.write(w, http.StatusOK, map[string]any{"runs": runs})
}

func knownState(s string) bool {
	for _, known := range domain.States() {
		if string(known) == s {
			return true
		}
	}
	return false
}

func (h *handler) get(w http.ResponseWriter, r *http.Request) {
	d, err := h.op.Get(r.Context(), domain.RunID(r.PathValue("id")))
	if err != nil {
		h.fail(w, err)
		return
	}
	h.write(w, http.StatusOK, detailOf(d))
}

func (h *handler) cancel(w http.ResponseWriter, r *http.Request) {
	id := domain.RunID(r.PathValue("id"))
	if _, err := h.op.Cancel(r.Context(), id); err != nil {
		h.fail(w, err)
		return
	}
	// The answer carries the tokens too: it reads the run again after the cancellation.
	d, err := h.op.Get(r.Context(), id)
	if err != nil {
		h.fail(w, err)
		return
	}
	h.write(w, http.StatusOK, present(d))
}

type eventJSON struct {
	At       string `json:"at"`
	RunID    string `json:"run_id"`
	State    string `json:"state"`
	Step     string `json:"step,omitempty"`
	ExitCode *int   `json:"exit_code,omitempty"`
}

// events writes one line each time the state or the step of the run changes, and ends with the first terminal state.
func (h *handler) events(w http.ResponseWriter, r *http.Request) {
	id := domain.RunID(r.PathValue("id"))
	d, err := h.op.Get(r.Context(), id)
	if err != nil {
		h.fail(w, err)
		return
	}
	w.Header().Set("Content-Type", "application/x-ndjson")
	flusher, _ := w.(http.Flusher)
	enc := json.NewEncoder(w)
	var lastState domain.State
	var lastStep string
	first := true
	for {
		run := d.Run
		if first || run.State() != lastState || run.CurrentStep() != lastStep {
			line := eventJSON{At: stamp(h.opts.Clock()), RunID: string(id), State: string(run.State()), Step: run.CurrentStep()}
			if run.State().IsTerminal() {
				line.ExitCode = run.ExitCode()
			}
			if err := enc.Encode(line); err != nil {
				return
			}
			if flusher != nil {
				flusher.Flush()
			}
			first, lastState, lastStep = false, run.State(), run.CurrentStep()
		}
		if run.State().IsTerminal() {
			return
		}
		select {
		case <-r.Context().Done():
			return
		case <-time.After(h.opts.Poll):
		}
		if d, err = h.op.Get(r.Context(), id); err != nil {
			h.opts.Log.Warn("a followed run could not be read", "run", id, "cause", err.Error())
			return
		}
	}
}

type groupJSON struct {
	Model  string     `json:"model"`
	Runs   int        `json:"runs"`
	Tokens tokensJSON `json:"tokens"`
}

func (h *handler) usage(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	project := q.Get("project")
	until, since := h.opts.Clock().UTC(), time.Time{}
	if project == "" {
		h.fail(w, &badQueryError{Field: "project"})
		return
	}
	if raw := q.Get("until"); raw != "" {
		parsed, err := time.Parse(time.RFC3339, raw)
		if err != nil {
			h.fail(w, &badQueryError{Field: "until"})
			return
		}
		until = parsed.UTC()
	}
	since = until.Add(-24 * time.Hour)
	if raw := q.Get("since"); raw != "" {
		parsed, err := time.Parse(time.RFC3339, raw)
		if err != nil {
			h.fail(w, &badQueryError{Field: "since"})
			return
		}
		since = parsed.UTC()
	}
	if !since.Before(until) {
		h.fail(w, &badQueryError{Field: "since"})
		return
	}
	buckets, err := h.op.Consumption(r.Context(), domain.UsageQuery{From: since, To: until, Project: domain.ProjectID(project)})
	if err != nil {
		h.fail(w, err)
		return
	}
	groups := make([]groupJSON, 0, len(buckets))
	for _, b := range buckets {
		groups = append(groups, groupJSON{Model: b.Model, Runs: b.Runs, Tokens: tokens(b.Total, b.Input, b.Output, b.Cache, b.UnknownBreakdown == 0)})
	}
	h.write(w, http.StatusOK, map[string]any{"project": project, "since": stamp(since), "until": stamp(until), "groups": groups})
}

// --- answers ---

func (h *handler) write(w http.ResponseWriter, status int, body any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	if err := json.NewEncoder(w).Encode(body); err != nil {
		h.opts.Log.Warn("a response could not be written", "cause", err.Error())
	}
}

type badBodyError struct{}

func (*badBodyError) Error() string {
	return "The body of the request is not the expected JSON document."
}

type badQueryError struct{ Field string }

func (*badQueryError) Error() string { return "A parameter of the request is missing or malformed." }

type problem struct {
	Code  string `json:"code"`
	Title string `json:"title"`
	Hint  string `json:"hint"`
	// Problem and File type an invalid stack, so that a client writes its own text without reading the hint.
	Problem string `json:"problem,omitempty"`
	File    string `json:"file,omitempty"`
	// Project, Step and Cause name the failed step of a preparation that is not ready (project_not_ready).
	Project string `json:"project,omitempty"`
	Step    string `json:"step,omitempty"`
	Cause   string `json:"cause,omitempty"`
	// Status is the HTTP status the forge answered, for forge_refused of a merge request only.
	Status int `json:"status,omitempty"`
}

type errorBody struct {
	Error problem `json:"error"`
}

// fail answers with the error shape of the contract.
func (h *handler) fail(w http.ResponseWriter, err error) {
	status, p := h.problemOf(err)
	h.write(w, status, errorBody{Error: p})
}

// problemOf gives the status and the error of the contract for err. The cause of an outage goes to the log and never
// to the caller.
func (h *handler) problemOf(err error) (int, problem) {
	status, code, title, hint := http.StatusInternalServerError, "unreachable", "L'opérateur n'a pas pu traiter la demande", "Réessayez dans un instant ; si l'erreur persiste, vérifiez l'état du cluster."
	var (
		unauthorized *UnauthorizedError
		project      *application.UnknownProjectError
		missing      *application.RunNotFoundError
		transition   *domain.InvalidTransitionError
		input        *application.InvalidInputError
		request      *domain.InvalidRequestError
		body         *badBodyError
		query        *badQueryError
		outage       *application.DependencyError
		badStack     *domain.InvalidStackError
		loadStack    *application.StackConversionError
		refused      *application.StackRefusedError
		noStacks     *application.StackUnsupportedError
		credentials  *application.CredentialsMissingError
		image        *application.ImageMissingError
		elsewhere    *application.ImageOutsideRegistryError
		notMergeable *application.BranchNotMergeableError
		noRequest    *application.MergeRequestNotFoundError
		notFF        *application.NotFastForwardError
		headMoved    *application.HeadMovedError
		forgeRefused *application.ForgeRefusedError
		forgeDown    *application.ForgeUnavailableError
		pending      *application.MergePendingError
		gateMissing  *application.GateNotConfiguredError
		exhausted    *application.BudgetExhaustedError
		unreadable   *application.BudgetUnreadableError
		invalidCap   *domain.InvalidCapError
	)
	switch {
	case errors.As(err, &exhausted):
		status, code = http.StatusConflict, "budget_exhausted"
		title = fmt.Sprintf("Le plafond du mois du projet « %s » est atteint", exhausted.Project)
		hint = fmt.Sprintf("Le projet a dépensé %s pour un plafond de %s ; aucune nouvelle exécution ne démarre. "+
			"Relevez le plafond mensuel sur la page Budget du projet : /budget?project=%s.",
			budgetAmount(exhausted.Kind, exhausted.Spent), budgetAmount(exhausted.Kind, exhausted.Cap), exhausted.Project)
		h.opts.Log.Info("a run request is refused over its budget", "project", exhausted.Project, "kind", exhausted.Kind, "spent", exhausted.Spent, "cap", exhausted.Cap)
	case errors.As(err, &unreadable):
		status, code = http.StatusServiceUnavailable, "budget_unreadable"
		title = fmt.Sprintf("La dépense du projet « %s » ne peut pas être lue", unreadable.Project)
		hint = "Aucune nouvelle exécution du projet ne démarre tant que sa dépense reste illisible ; les exécutions en cours continuent. " +
			"Réessayez dans une minute ; si l'erreur persiste, vérifiez le stockage de la consommation de l'opérateur."
		if unreadable.Unpriced > 0 {
			hint = fmt.Sprintf("Ce mois-ci, le projet a consommé %s jetons d'un modèle absent de la table des prix ; leur coût en euros est inconnu. "+
				"Aucune nouvelle exécution ne démarre tant que le plafond en euros reste fixé. Retirez ce plafond sur la page Budget du projet, "+
				"ou mettez l'opérateur à jour vers une version dont la table des prix contient ce modèle.", grouped(unreadable.Unpriced))
			h.opts.Log.Warn("a budget cannot be checked", "project", unreadable.Project, "kind", domain.CapEuros, "unpriced", unreadable.Unpriced)
		} else {
			h.opts.Log.Error("a budget cannot be checked", "project", unreadable.Project, "cause", rootCause(err))
		}
	case errors.As(err, &invalidCap):
		status, code = http.StatusUnprocessableEntity, "budget_invalid"
		title, hint = "Un plafond doit être supérieur à zéro", "Saisissez un montant supérieur à zéro, ou videz le champ pour retirer le plafond."
	case errors.As(err, &notMergeable):
		status, code = http.StatusBadRequest, "branch_not_mergeable"
		title, hint = "Cette branche ne se fusionne pas depuis le tableau de bord", "Seules les branches change/<change> et docs/propose-<change> se fusionnent, dans la branche par défaut du dépôt."
	case errors.As(err, &noRequest):
		status, code = http.StatusNotFound, "merge_request_not_found"
		title, hint = "La forge n'a pas cette demande de fusion", "Vérifiez le numéro, ou ouvrez la demande de fusion de la branche avant de la fusionner."
	case errors.As(err, &notFF):
		status, code = http.StatusConflict, "not_fast_forward"
		title, hint = "La branche par défaut a avancé depuis la vérification", "Rien n'a été fusionné. Relancez la vérification de la branche pour y intégrer la branche par défaut."
	case errors.As(err, &headMoved):
		status, code = http.StatusConflict, "head_moved"
		title, hint = "La branche a avancé depuis la vérification", "Rien n'a été fusionné. Relancez la vérification sur le nouveau commit de la branche."
	case errors.As(err, &pending):
		status, code = http.StatusBadGateway, "merge_pending"
		title, hint = "La forge n'a pas fini de calculer la demande de fusion", "Rien n'a été fusionné : la forge n'a confirmé ni la tête ni la possibilité de fusionner en 60 secondes. Relancez la fusion dans un instant."
	case errors.As(err, &gateMissing):
		status, code = http.StatusBadGateway, "gate_not_configured"
		title, hint = "Le compte de porte de la forge n'est pas configuré", "Rien n'a été envoyé à la forge : ce projet passe par le compte de porte, dont l'opérateur n'a pas de jeton. Déposez le jeton du compte de porte dans le secret de l'opérateur, puis réessayez."
		h.opts.Log.Error("the gate account token is not configured", "cause", rootCause(err))
	case errors.As(err, &forgeRefused):
		status, code = http.StatusBadGateway, "forge_refused"
		title, hint = "La forge a refusé la fusion", "Rien n'a été fusionné. Vérifiez dans les réglages du dépôt que la fusion en avance rapide (fast-forward) est permise, et les droits du compte de forge du projet."
	case errors.As(err, &forgeDown):
		status, code = http.StatusBadGateway, "forge_unavailable"
		title, hint = "L'opérateur ne peut pas joindre la forge", "Rien n'a été fusionné. Réessayez dans un instant ; si l'erreur persiste, vérifiez la forge et NEXUS_OPERATOR_FORGE_URL de l'opérateur."
		h.opts.Log.Error("a request failed on the forge", "cause", rootCause(err))
	case errors.As(err, &unauthorized):
		status, code, title, hint = http.StatusUnauthorized, "unauthorized", "L'accès est refusé", "Vérifiez le jeton d'accès, par exemple le jeton d'API de l'opérateur."
	case errors.As(err, &project):
		status, code = http.StatusNotFound, "project_unknown"
		title, hint = fmt.Sprintf("Le projet « %s » n'existe pas", project.Project), "Déclarez-le avec l'opérateur, ou vérifiez son nom avec susan list."
	case errors.As(err, &missing):
		status, code = http.StatusNotFound, "run_unknown"
		title, hint = fmt.Sprintf("Le run « %s » n'existe pas", missing.Run), "Vérifiez l'identifiant avec susan list."
	case errors.As(err, &transition):
		status, code, title, hint = http.StatusConflict, "run_terminal", "Le run est déjà terminé", "Un run terminé ne s'annule pas. Lancez-en un nouveau avec susan submit."
	case errors.As(err, &input):
		status, code = http.StatusUnprocessableEntity, "input_invalid"
		title, hint = "Le nom d'une entrée est refusé", "Un nom d'entrée ne contient que des lettres, des chiffres, « - », « _ » et « . »."
	case errors.As(err, &request):
		status, code = http.StatusUnprocessableEntity, "input_invalid"
		title, hint = "La demande est incomplète", fmt.Sprintf("Renseignez le champ « %s ».", request.Field)
	case errors.As(err, &badStack):
		status, code = http.StatusUnprocessableEntity, "stack_invalid"
		title, hint = "La stack du run n'est pas valable", stackHint(badStack)
	case errors.As(err, &loadStack):
		status, code = http.StatusUnprocessableEntity, "stack_invalid"
		title, hint = "Les fichiers Compose de la stack ne se chargent pas", "Corrigez-les : "+rootCause(err)+"."
	case errors.As(err, &refused):
		status, code = http.StatusUnprocessableEntity, "stack_refused"
		title, hint = "Le run est refusé pour des services de la stack", refusalHint(refused.Warnings)
	case errors.As(err, &noStacks):
		status, code = http.StatusUnprocessableEntity, "stack_unsupported"
		title, hint = "Cet opérateur ne lance pas de stack", "Lancez le run sans le champ « stack »."
	case errors.As(err, &credentials) && credentials.Directory != "":
		status, code = http.StatusUnprocessableEntity, "credentials_missing"
		title = fmt.Sprintf("Le projet « %s » n'a pas ses identifiants : il manque dans le dossier %s les fichiers %s", credentials.Project, credentials.Directory, strings.Join(credentials.Keys, ", "))
		hint = fmt.Sprintf("Créez un fichier par clé dans %s (anthropic-api-key : la clé du modèle ; forge-user et forge-token : le compte de forge du projet), "+
			"puis chmod 600 sur chacun. Aucun run n'a été créé.", credentials.Directory)
	case errors.As(err, &credentials):
		status, code = http.StatusUnprocessableEntity, "credentials_missing"
		title = fmt.Sprintf("Le projet « %s » n'a pas ses identifiants : le Secret %s manque ou n'a pas les clés %s", credentials.Project, credentials.Secret, strings.Join(credentials.Keys, ", "))
		hint = credentialsHint(credentials)
	case errors.As(err, &image):
		status, code = http.StatusUnprocessableEntity, "image_missing"
		title = fmt.Sprintf("L'image de l'agent « %s » n'est pas disponible pour les runs", image.Image)
		hint = fmt.Sprintf("Sur le cluster, poussez l'image du projet, construite à partir de nexus-runner, dans le registre (docker push %s, par le port-forward "+
			"du registre comme deploy/helm/nexus-factory/push-images.sh). Avec le moteur docker, placez-la sur le poste sous ce nom (docker pull %s, "+
			"ou docker tag <image construite> %s). Ou corrigez runtime.image dans .awf/factory.json. Aucun run n'a été créé.", image.Image, image.Image, image.Image)
	case errors.As(err, &elsewhere):
		status, code = http.StatusUnprocessableEntity, "image_outside_registry"
		title = fmt.Sprintf("L'image de l'agent « %s » n'est pas dans le registre du cluster, %s", elsewhere.Image, elsewhere.Registry)
		hint = fmt.Sprintf("Les nœuds ne tirent l'image de l'agent que de %s, et l'opérateur ne vérifie qu'elle : poussez l'image dans ce registre "+
			"(docker push), puis nommez-la %s/<propriétaire>/<nom>:<étiquette> dans runtime.image de .awf/factory.json. Aucun run n'a été créé.",
			elsewhere.Registry, elsewhere.Registry)
	case errors.As(err, &body):
		status, code = http.StatusBadRequest, "input_invalid"
		title, hint = "La demande n'est pas le document JSON attendu", "Envoyez un objet avec « project », « workflow » et « inputs » (des noms associés à des chaînes), de 1 Mo au plus."
	case errors.As(err, &query):
		status, code = http.StatusBadRequest, "input_invalid"
		title, hint = "Un paramètre de la requête est absent ou mal formé", fmt.Sprintf("Corrigez le paramètre « %s » : un état connu, ou une date RFC 3339 pour since et until, since précédant until.", query.Field)
	case errors.As(err, &outage):
		status, title = http.StatusServiceUnavailable, "L'opérateur ne peut pas joindre le cluster"
		h.opts.Log.Error("a request failed on a dependency", "port", outage.Port, "op", outage.Op, "cause", rootCause(err))
	default:
		h.opts.Log.Error("a request failed", "cause", rootCause(err))
	}
	p := problem{Code: code, Title: title, Hint: hint}
	if badStack != nil {
		p.Problem, p.File = string(badStack.Problem), badStack.File
	}
	if forgeRefused != nil {
		p.Status = forgeRefused.Status
	}
	return status, p
}

func stackHint(e *domain.InvalidStackError) string {
	switch e.Problem {
	case domain.NoComposeFile:
		return "Listez au moins un fichier dans « stack.compose »."
	case domain.NoRepository:
		return "Renseignez « stack.repository.url » et « stack.repository.ref »."
	case domain.MissingFile:
		return fmt.Sprintf("Ajoutez « %s » à « stack.files » : « stack.compose » le cite.", e.File)
	case domain.UnsafeFileName:
		return fmt.Sprintf("Le nom « %s » sort du dossier de la stack : utilisez un chemin relatif sans « .. ».", e.File)
	default:
		return "Les fichiers de la stack ne dépassent pas 1 Mo au total."
	}
}

func refusalHint(list []domain.Warning) string {
	parts := make([]string, 0, len(list))
	for _, w := range list {
		parts = append(parts, fmt.Sprintf("%s (%s : %s)", w.Service, w.Feature, w.Reason))
	}
	return "Corrigez : " + strings.Join(parts, " ; ") + "."
}

func rootCause(err error) string {
	for next := errors.Unwrap(err); next != nil; next = errors.Unwrap(err) {
		err = next
	}
	return err.Error()
}

// credentialsHint names the nexusadm command that fills each missing key of the credentials Secret of a project: the key of
// the model of the cluster, which every project without a key of its own receives at its next run, and the forge account,
// which the preparation issues again.
func credentialsHint(e *application.CredentialsMissingError) string {
	var model, forge bool
	for _, k := range e.Keys {
		if slices.Contains(application.ModelKeys, k) {
			model = true
		} else {
			forge = true
		}
	}
	var steps []string
	if model {
		steps = append(steps, "Posez la clé du modèle du cluster avec nexusadm model-key set : le projet la reçoit à son prochain run.")
	}
	if forge {
		steps = append(steps, fmt.Sprintf("Relancez nexusadm project create %s : la préparation émet le compte Forgejo du projet.", e.Project))
	}
	return strings.Join(steps, " ") + " Puis relancez le run. Aucun run n'a été créé."
}
