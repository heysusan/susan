// Command nexus-dashboard is the control plane of the requests: it follows the items, takes the questions that the runs ask, shows
// them in the view "À traiter par vous", and resumes a run when you answer. It reads the pull requests on Forgejo and drives the
// operator over its HTTP API.
package main

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/gplanchat/susan/internal/projects/infrastructure/forgejo"
)

func main() { os.Exit(run()) }

func run() int {
	log := slog.New(slog.NewJSONHandler(os.Stderr, nil))
	cfg, err := parse(os.Getenv, os.ReadFile)
	if err != nil {
		reportUsage(log, err)
		return 2
	}
	forge, err := forgeFromEnv(os.Getenv)
	if err != nil {
		var missing *forgejo.MissingSettingError
		if errors.As(err, &missing) {
			log.Error("the dashboard cannot start", "variable", missing.Variable)
			return 2
		}
		log.Error("the dashboard cannot start", "cause", err)
		return 2
	}
	a, err := build(cfg, forge, log)
	if err != nil {
		reportUsage(log, err)
		return 1
	}
	defer a.db.Close() //nolint:errcheck // the process ends

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT)
	defer stop()
	go a.run(ctx, cfg, log)

	server := newHTTPServer(cfg.Addr, a.handler, time.Minute)
	go func() {
		<-ctx.Done()
		shutdown, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_ = server.Shutdown(shutdown)
	}()
	log.Info("the dashboard listens", "addr", cfg.Addr)
	if err := server.ListenAndServe(); !errors.Is(err, http.ErrServerClosed) {
		log.Error("the dashboard stopped", "cause", err)
		return 1
	}
	return 0
}

// newHTTPServer is the server of the dashboard. The relay lifts readTimeout on the event stream of a run.
func newHTTPServer(addr string, h http.Handler, readTimeout time.Duration) *http.Server {
	return &http.Server{Addr: addr, Handler: h, ReadHeaderTimeout: 10 * time.Second, ReadTimeout: readTimeout, IdleTimeout: 2 * time.Minute}
}

func reportUsage(log *slog.Logger, err error) {
	var usage *UsageError
	if errors.As(err, &usage) {
		log.Error("the dashboard cannot start", "variable", usage.Variable, "cause", errors.Unwrap(err))
		return
	}
	log.Error("the dashboard cannot start", "cause", err)
}
