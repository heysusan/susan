package main

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"log/slog"
	"net/http"
	"os"
	"sync/atomic"
	"time"

	runsapp "github.com/gplanchat/susan/internal/runs/application"
	runsdomain "github.com/gplanchat/susan/internal/runs/domain"
	runsmemory "github.com/gplanchat/susan/internal/runs/infrastructure/memory"
	runsmercure "github.com/gplanchat/susan/internal/runs/infrastructure/mercure"
	runsoperator "github.com/gplanchat/susan/internal/runs/infrastructure/operator"
	"github.com/gplanchat/susan/internal/runs/infrastructure/workflowfiles"
	runshttp "github.com/gplanchat/susan/internal/runs/ui/httpapi"
)

// silentPublisher stands in when no Mercure hub is set: the runs are served, only the live updates are not published.
type silentPublisher struct{}

func (silentPublisher) Publish(context.Context, []runsdomain.Event) error { return nil }

// runsAPI is the read side of the runs: the operator is read at each interval, the runs are kept in memory and served under
// /api/runs and /api/source. Every access decision on the runs will be taken here, in front of the operator, which then only
// filters what the dashboard asks for.
type runsAPI struct {
	sync         *runsapp.SyncRuns
	repo         runsapp.RunRepository
	publisher    runsapp.EventPublisher // what the sync of the runs publishes to
	workflows    runsapp.WorkflowSource // the definitions of the workflows of the runs of the operator
	handler      http.Handler
	bootstrapped atomic.Bool           // set once the operator was read: before, an unlisted run is unknown, not missing
	after        func(context.Context) // when set, called by poll after each read of the operator that succeeded
}

// wrap, when set, wraps the publisher of the runs (the eviction of the change progress).
func newRunsAPI(cfg Config, tlsConfig *tls.Config, log *slog.Logger, wrap func(runsapp.EventPublisher) runsapp.EventPublisher) *runsAPI {
	repo := runsmemory.NewRepository()
	var publisher runsapp.EventPublisher = silentPublisher{}
	if cfg.MercureURL != "" {
		publisher = runsmercure.New(cfg.MercureURL, cfg.MercureSecret, cfg.MercureIssuer, &http.Client{Timeout: 5 * time.Second})
	}
	if wrap != nil {
		publisher = wrap(publisher)
	}
	// The operator keeps no definition: the workflows of its runs are the files of the declared folders.
	files := workflowfiles.New(cfg.WorkflowDirs...)
	opts := []runsoperator.Option{runsoperator.WithWorkflows(files.Known)}
	if tlsConfig != nil {
		opts = append(opts, runsoperator.WithTLS(tlsConfig))
	}
	if cfg.OperatorPlaintext {
		opts = append(opts, runsoperator.WithPlaintext())
	}
	source := runsapp.NewMergedSource(runsapp.Named("operator", runsoperator.New(cfg.OperatorURL, cfg.OperatorTokenFile, log, opts...)))
	sync := runsapp.NewSyncRuns(source, repo, publisher, time.Now)
	server := runshttp.NewServer(runsapp.NewListRuns(repo), runsapp.NewGetRun(repo), runsapp.NewGetRunWorkflow(repo, files), sync, time.Now, log)
	return &runsAPI{sync: sync, repo: repo, publisher: publisher, workflows: files, handler: http.StripPrefix("/api", server.Handler())}
}

// routes are the read routes of the runs. The agent routes under /api/runs/{id}/ (events, state, requests, usage) keep their own
// handler: the patterns below do not match them.
func (r *runsAPI) routes(mux *http.ServeMux) {
	for _, pattern := range []string{"GET /api/runs", "GET /api/runs/{id}", "GET /api/runs/{id}/workflow", "GET /api/source"} {
		mux.Handle(pattern, r.handler)
	}
}

// once reads the operator: the first time as a bootstrap, afterwards as an update.
func (r *runsAPI) once(ctx context.Context) error {
	if !r.bootstrapped.Load() {
		err := r.sync.Bootstrap(ctx)
		r.bootstrapped.Store(r.sync.Status().Available)
		return err
	}
	return r.sync.Execute(ctx)
}

// poll reads the operator every interval until ctx ends, and logs only the change between failing and recovered.
func (r *runsAPI) poll(ctx context.Context, every time.Duration, log *slog.Logger) {
	ticker := time.NewTicker(every)
	defer ticker.Stop()
	failing := false
	for {
		err := r.once(ctx)
		switch {
		case err != nil && !failing:
			log.Warn("the runs of the operator could not be read", "cause", err)
		case err == nil && failing:
			log.Info("the runs of the operator are read again")
		}
		failing = err != nil
		if err == nil && r.after != nil {
			r.after(ctx)
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

// operatorTLS trusts the authority of the operator when one is given, and the system roots otherwise (nil).
func operatorTLS(caFile string) (*tls.Config, error) {
	if caFile == "" {
		return nil, nil
	}
	pem, err := os.ReadFile(caFile)
	if err != nil {
		return nil, &UsageError{Variable: "NEXUS_OPERATOR_CA", Err: err}
	}
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(pem) {
		return nil, &UsageError{Variable: "NEXUS_OPERATOR_CA"}
	}
	return &tls.Config{RootCAs: pool, MinVersion: tls.VersionTLS12}, nil
}
