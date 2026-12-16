package main

import (
	"context"
	"crypto/rand"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/gplanchat/susan/cmd/nexus-dashboard/operatorclient"
	"github.com/gplanchat/susan/cmd/nexus-dashboard/wiring"
	costsapp "github.com/gplanchat/susan/internal/costs/application"
	"github.com/gplanchat/susan/internal/costs/infrastructure/prices"
	costshttp "github.com/gplanchat/susan/internal/costs/ui/httpapi"
	opapp "github.com/gplanchat/susan/internal/operator/application"
	opdomain "github.com/gplanchat/susan/internal/operator/domain"
	"github.com/gplanchat/susan/internal/projects/application"
	"github.com/gplanchat/susan/internal/projects/infrastructure/forgejo"
	"github.com/gplanchat/susan/internal/projects/infrastructure/mercure"
	"github.com/gplanchat/susan/internal/projects/infrastructure/ntfy"
	"github.com/gplanchat/susan/internal/projects/infrastructure/openspec"
	"github.com/gplanchat/susan/internal/projects/infrastructure/sqlite"
	"github.com/gplanchat/susan/internal/projects/ui/httpapi"
	runsapp "github.com/gplanchat/susan/internal/runs/application"
	"github.com/gplanchat/susan/internal/runs/ui/webui"
)

// app is the assembled dashboard: the use cases of the requests and the items, their adapters, and the HTTP handler.
type app struct {
	handler http.Handler
	svc     *application.Service
	sync    *application.ForgeSync
	states  *sqlite.StateStore
	db      *sqlite.DB
	runs    *runsAPI
	merges  *wiring.MergeFollowUp
}

// syncRuns reads the runs of the operator once.
func (a *app) syncRuns(ctx context.Context) error { return a.runs.once(ctx) }

// build joins the contexts. forge is the pull request source: the Forgejo adapter in production, a fake in a test.
func build(cfg Config, forge application.Forge, log *slog.Logger) (*app, error) {
	table, err := prices.Load()
	if err != nil {
		return nil, err
	}
	db, err := sqlite.Open(cfg.DatabasePath)
	if err != nil {
		return nil, err
	}
	operatorTLSConfig, err := operatorTLS(cfg.OperatorCA)
	if err != nil {
		return nil, err
	}
	httpClient := &http.Client{} // no Timeout: each call of operatorclient sets its own deadline (MergeAt waits 75 s)
	if operatorTLSConfig != nil {
		httpClient.Transport = &http.Transport{TLSClientConfig: operatorTLSConfig}
	}
	op := &operatorclient.Client{BaseURL: cfg.OperatorURL, Token: string(cfg.OperatorToken), HTTP: httpClient}
	tokens, err := opapp.NewRunTokens(cfg.TokenKey)
	if err != nil {
		return nil, err
	}
	links := db.Links()
	directory := &application.ProjectDirectory{Source: op, Log: log}
	catalog := &application.RepositoryCatalog{Directory: directory, Now: time.Now, StaleAfter: 5 * cfg.Refresh, Log: log}
	if lister, ok := forge.(application.RepositoryLister); ok {
		catalog.Lister = lister // the Forgejo adapter; a test's fake forge or no forge at all leaves the list unavailable
	}
	if milestones, ok := forge.(application.MilestoneLister); ok {
		catalog.Milestones = milestones
	}
	if organizations, ok := forge.(application.OrganizationLister); ok {
		catalog.Organizations = organizations
	}
	sync := &application.ForgeSync{Forge: forge, Directory: directory, Catalog: catalog, Now: time.Now, StaleAfter: 5 * cfg.Refresh, Log: log}

	stacks := stackSource(cfg, forge, directory, log) // one reader for the first runs and the resumed ones: same branch rule
	validator, err := changeValidator(cfg, forge)
	if err != nil {
		return nil, err
	}
	forgeFacts := application.ForgeFacts{Sync: sync, Gated: directory.Gated}
	svc := &application.Service{
		Items: db.Items(), Requests: db.Requests(), States: db.States(), Confirmations: db.Confirmations(), RunItems: links,
		Facts: application.CombineFacts{
			application.ConfirmationFacts{Confirmations: db.Confirmations()},
			wiring.Facts{Links: links, Op: op},
			forgeFacts,
		},
		Branches: forgeFacts,
		Runs:     wiring.Starter{Op: op, Stacks: stacks, Projects: directory, Preparer: op, Log: log}, Canceller: op, MergeRequests: op, Links: links,
		Resumer: wiring.Resumer{Links: links, Op: op, Stacks: stacks}, Activity: wiring.RunActivity{Op: op}, Budgets: op, Notifier: notifier(cfg, log),
		Validator: validator, IDs: randomIDs{}, Log: log, Now: time.Now,
		Settings:   application.Settings{BaseURL: cfg.BaseURL, Delays: cfg.Delays, AgentTickets: cfg.AgentTickets, SSO: cfg.SSO, Acceptors: cfg.Acceptors},
		GateEvents: links, Gated: directory.Gated, ProjectName: directory.Name,
		Directory: directory, Catalog: catalog, Favorites: db.Favorites(), Waivers: db.Waivers(),
	}
	var evict func(runsapp.EventPublisher) runsapp.EventPublisher
	if progress := changeProgress(cfg, forge, directory); progress != nil {
		svc.Progress = progress // a nil *ChangeReader in the interface would not compare to nil
		svc.Reviews = progress
		evict = func(next runsapp.EventPublisher) runsapp.EventPublisher {
			return wiring.ProgressEviction{Next: next, Runs: links, Items: db.Items(), Progress: progress, Log: log}
		}
	}
	// « Fusionner »: the merge records of the links, the heads of the branches on the forge, and the follow-up of the merge
	// runs that end (design D5 of dashboard-merge-and-deploy).
	svc.MergeRecords = links
	if files, ok := forge.(wiring.GateFiles); ok {
		svc.GateReader = &wiring.GateReader{Files: files, Directory: directory}
	}
	if files, ok := forge.(wiring.FileSource); ok {
		svc.BranchHeads = wiring.BranchHeads{Files: files, Directory: directory}
	}
	merges := &wiring.MergeFollowUp{Merges: links, Op: op, Finish: svc, Log: log}
	wrap := func(next runsapp.EventPublisher) runsapp.EventPublisher {
		merges.Next = next
		if evict != nil {
			return evict(merges)
		}
		return merges
	}
	if cfg.MercureURL != "" {
		svc.Events = mercure.New(cfg.MercureURL, cfg.MercureSecret, cfg.MercureIssuer, &http.Client{Timeout: 10 * time.Second})
	}

	api := httpapi.NewServer(svc, wiring.Auth{Tokens: runTokens{tokens}}, wiring.Relay{Op: op}, log)
	api.Roots = links
	api.Repositories = catalog
	api.OperatorAuth = operatorIdentity{tokens}
	api.ClientAuth = clientToken(cfg.ClientToken)
	api.LocalWrites = func(r *http.Request) bool { return cfg.SSO || webui.LocalHost(r) }
	api.Preparer = repositoryPreparer{readiness: wiring.RepositoryReadiness{Operator: op, Image: cfg.RunnerImage}}
	if files, ok := forge.(wiring.ReadinessFiles); ok {
		api.Preparer = repositoryPreparer{readiness: wiring.RepositoryReadiness{Files: files, Operator: op, Image: cfg.RunnerImage}}
	}
	api.PullRequests = pullRequestOpener{op: op, refresh: sync.Refresh, log: log}
	if cfg.SSO {
		api.Author = signedInAuthor
	}

	runs := newRunsAPI(cfg, operatorTLSConfig, log, wrap)
	costs := &costsapp.Service{
		Runs: wiring.CostRuns{Repo: runs.repo}, Items: wiring.CostItems{Items: db.Items(), Links: links},
		Prices: table, Rates: cfg.Rates, Now: time.Now,
	}
	svc.RunFacts = wiring.RunFacts{Repo: runs.repo, Workflows: runs.workflows, Read: runs.bootstrapped.Load}
	svc.Costs = wiring.EstimateCosts{Repo: runs.repo, Prices: table, Rates: cfg.Rates, Now: time.Now}

	mux := http.NewServeMux()
	runs.routes(mux)
	mux.Handle("/api/costs/", http.StripPrefix("/api", costshttp.NewServer(costs, log).Handler()))
	mux.Handle("/api/forge/webhook", httpapi.WebhookHandler(sync, log))
	relay, _ := newRelay(cfg.OperatorBase, cfg.OperatorToken, operatorTLSConfig, log)
	mux.Handle("/api/operator/", clientAuth(clientToken(cfg.ClientToken), relay))
	mux.Handle("/api/", http.StripPrefix("/api", api.Handler()))
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) })
	if cfg.WebDir != "" {
		mux.Handle("/", webui.Pages(http.FileServer(http.Dir(cfg.WebDir)), cfg.Edition, cfg.HubURL, cfg.ForgePublicURL, cfg.SSO))
	}
	return &app{handler: mux, svc: svc, sync: sync, states: db.States(), db: db, runs: runs, merges: merges}, nil
}

// run keeps the forge catch-up, the deadlines and the purge of old state files going until ctx ends.
func (a *app) run(ctx context.Context, cfg Config, log *slog.Logger) {
	go a.sync.Run(ctx, time.Tick(cfg.Refresh))
	go a.runs.poll(ctx, cfg.Poll, log)
	go a.merges.Sweep(ctx) // the merge runs that ended while the dashboard was down
	expire, purge := time.NewTicker(cfg.ExpireEvery), time.NewTicker(time.Hour)
	defer expire.Stop()
	defer purge.Stop()
	for {
		select {
		case <-expire.C:
			if err := a.svc.ExpireDue(ctx); err != nil {
				log.Error("deadlines not handled", "cause", err)
			}
		case <-purge.C:
			if n, err := a.states.Purge(ctx, time.Now()); err != nil {
				log.Error("state files not purged", "cause", err)
			} else if n > 0 {
				log.Info("state files purged", "count", n)
			}
		case <-ctx.Done():
			return
		}
	}
}

func notifier(cfg Config, log *slog.Logger) application.Notifier {
	if cfg.NtfyURL == "" {
		return logNotifier{log}
	}
	return &ntfy.Notifier{Server: cfg.NtfyURL, Topic: cfg.NtfyTopic, Token: string(cfg.NtfyToken)}
}

// overrunNotifier returns the ntfy client when an ntfy server is set, logNotifier otherwise, as notifier does.
func overrunNotifier(cfg Config, log *slog.Logger) application.OverrunNotifier {
	if cfg.NtfyURL == "" {
		return logNotifier{log}
	}
	return &ntfy.Notifier{Server: cfg.NtfyURL, Topic: cfg.NtfyTopic, Token: string(cfg.NtfyToken)}
}

// logNotifier stands in when no ntfy server is set: the request is in the view, only the link is not sent.
type logNotifier struct{ log *slog.Logger }

// NotifyOverrun logs the notice of an exhausted cap.
func (n logNotifier) NotifyOverrun(_ context.Context, o application.OverrunNotice) error {
	n.log.Info("a cap of a project is exhausted", "project", o.Project, "kind", o.Kind, "spent", o.Spent, "cap", o.Cap, "link", o.Link)
	return nil
}

func (n logNotifier) Notify(_ context.Context, note application.Notification) error {
	n.log.Info("a request waits for an answer", "request", note.RequestID, "link", note.Link, "overdue", note.Overdue)
	return nil
}

// operatorIdentity checks the identity the operator presents for a run, made with the same key as the run tokens.
type operatorIdentity struct{ tokens *opapp.RunTokens }

func (o operatorIdentity) Valid(run, presented string) bool {
	return o.tokens.ValidOperator(opdomain.RunID(run), presented)
}

// randomIDs makes the identifiers of new items.
type randomIDs struct{}

func (randomIDs) New() string { return "item-" + strings.ToLower(rand.Text()[:10]) }

// runTokens checks the token of a run against the key of the operator, which made it.
type runTokens struct{ tokens *opapp.RunTokens }

func (r runTokens) Valid(run, presented string) bool {
	return r.tokens.Valid(opdomain.RunID(run), presented)
}

// stackSource reads the stack of a project from the forge when the forge is the real one, which can read files: a test's fake
// forge, or no forge at all, gives runs without services beside their agent.
func stackSource(cfg Config, forge application.Forge, directory *application.ProjectDirectory, log *slog.Logger) wiring.StackSource {
	files, ok := forge.(wiring.FileSource)
	if !ok {
		return nil
	}
	return wiring.StackReader{Files: files, Directory: directory, Log: log, Branch: cfg.StackBranch}
}

// The Forgejo adapter is the forge the validator reads with NEXUS_DASHBOARD_CHANGE_SOURCE=forge.
var _ openspec.ForgeFiles = (*forgejo.Forge)(nil)

// changeValidator gives the validator of « Prêt » that NEXUS_DASHBOARD_CHANGE_SOURCE names. With forge, it reads the change
// at the head of the same branch as the progress of the board, so that « Prêt » sees the acceptance the card shows.
func changeValidator(cfg Config, forge application.Forge) (application.ChangeValidator, error) {
	if cfg.ChangeSource != changeSourceForge {
		return &openspec.Validator{Dir: cfg.RepoDir}, nil
	}
	files, ok := forge.(openspec.ForgeFiles)
	if !ok {
		return nil, &UsageError{Variable: "NEXUS_DASHBOARD_CHANGE_SOURCE", Err: errNoForgeFiles}
	}
	return &openspec.ForgeValidator{Files: files, Branch: cfg.StackBranch}, nil
}

// changeProgress reads the progress of a change from the forge when the forge is the real one, which can read files and
// directories: a test's fake forge gives items without progress.
func changeProgress(cfg Config, forge application.Forge, directory *application.ProjectDirectory) *wiring.ChangeReader {
	files, ok := forge.(wiring.ChangeFiles)
	if !ok {
		return nil
	}
	return &wiring.ChangeReader{Files: files, Directory: directory, Branch: cfg.StackBranch, Gated: directory.Gated, TTL: 30 * time.Second, Now: time.Now}
}
