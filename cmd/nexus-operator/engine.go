package main

import (
	"context"
	"log/slog"
	"os/signal"
	"syscall"

	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/log/zap"
)

// Engine is where the operator records its runs and how it launches them.
type Engine string

const (
	// EngineKubernetes records the runs as WorkflowRun resources and launches each one in a Job, with nexus-collector.
	EngineKubernetes Engine = "kubernetes"
	// EngineDocker records the runs in a SQLite database and launches each one in a container, without nexus-collector.
	// It is made for local development under Docker Compose.
	EngineDocker Engine = "docker"
)

var engines = []string{string(EngineKubernetes), string(EngineDocker)}

// unknownEngineError tells that NEXUS_OPERATOR_ENGINE is missing or holds something else than an engine. Allowed lists the
// values it may hold; the value it held is not kept.
type unknownEngineError struct{ Allowed []string }

func (*unknownEngineError) Error() string {
	return "The engine of the operator is missing or unknown."
}

// parseEngine reads the engine of the operator. The variable is required and has no default: an operator that fell back on
// kubernetes on a workstation would fail on the connection to a cluster, which says nothing of the setting to give.
func parseEngine(getenv func(string) string) (Engine, error) {
	switch engine := Engine(getenv("NEXUS_OPERATOR_ENGINE")); engine {
	case EngineKubernetes, EngineDocker:
		return engine, nil
	}
	return "", &UsageError{Variable: "NEXUS_OPERATOR_ENGINE", Err: &unknownEngineError{Allowed: engines}}
}

// start reads the settings of the engine and runs the operator on it. Only the adapters of that engine are assembled: the
// docker engine never reads a Kubernetes configuration.
func start(engine Engine, getenv func(string) string, readFile func(string) ([]byte, error), log *slog.Logger) error {
	if engine == EngineDocker {
		cfg, err := parseDocker(getenv, readFile)
		if err != nil {
			return err
		}
		ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT)
		defer stop()
		return runDocker(ctx, cfg, log)
	}
	cfg, err := parse(getenv, readFile)
	if err != nil {
		return err
	}
	ctrl.SetLogger(zap.New())
	return run(cfg, ctrl.GetConfigOrDie(), log)
}
