package main

import (
	"bytes"
	"context"
	"errors"
	costprices "github.com/gplanchat/susan/internal/costs/infrastructure/prices"
	"log/slog"
	"net"
	"net/http"
	"os"
	"strings"
	"time"

	"google.golang.org/grpc"

	agentv1 "github.com/gplanchat/susan/internal/agentproto/nexus/agent/v1"
	"github.com/gplanchat/susan/internal/operator/application"
	"github.com/gplanchat/susan/internal/operator/domain"
	"github.com/gplanchat/susan/internal/operator/infrastructure/compose"
	"github.com/gplanchat/susan/internal/operator/infrastructure/controlplane"
	"github.com/gplanchat/susan/internal/operator/infrastructure/docker"
	"github.com/gplanchat/susan/internal/operator/infrastructure/forgejo"
	"github.com/gplanchat/susan/internal/operator/infrastructure/sqlite"
	"github.com/gplanchat/susan/internal/operator/ui/httpapi"
)

// DockerConfig is what the operator reads from its environment with the docker engine. It reads no Kubernetes setting,
// and no certificate: under Docker Compose the flows of the runs and the API are in clear on the Compose network.
type DockerConfig struct {
	Database    string             // NEXUS_OPERATOR_DATABASE: the SQLite file of the runs, on a volume
	Socket      string             // NEXUS_OPERATOR_DOCKER_SOCKET: the socket of the Docker engine, /var/run/docker.sock by default
	RunnerImage string             // NEXUS_OPERATOR_RUNNER_IMAGE: the nexus-runner image of the runs
	Runtime     string             // NEXUS_OPERATOR_DOCKER_RUNTIME: the OCI runtime of the runs (runsc for gVisor), empty for the default
	Network     string             // NEXUS_OPERATOR_DOCKER_NETWORK: the Docker network where the containers reach the operator
	Endpoint    string             // NEXUS_OPERATOR_ENDPOINT: host:port of the gRPC flow, as the containers reach it
	Projects    []domain.ProjectID // NEXUS_OPERATOR_PROJECTS: the projects served, separated by commas
	// ProjectList is NEXUS_OPERATOR_PROJECTS with the repository of each entry <project>[=<repository>].
	ProjectList  []application.ProjectRepository
	DashboardURL string
	// CredentialsDir is NEXUS_OPERATOR_CREDENTIALS_DIR: the folder of the credentials of the projects, <dir>/<project>/<key>.
	// Empty: the runs with a stack are refused.
	CredentialsDir string
	// ForgeCA is the content of NEXUS_OPERATOR_FORGE_CA_FILE: the authority of the forge, for the clone and the push.
	ForgeCA []byte
	// ExecAddr is NEXUS_OPERATOR_EXEC_ADDR, where the relay of nexus-exec listens (:7444); ExecEndpoint is that relay as
	// the agents reach it: the host of NEXUS_OPERATOR_ENDPOINT with the port of ExecAddr.
	ExecAddr, ExecEndpoint string
	GRPCAddr               string
	APIAddr                string
	TokenKey               []byte
	APIToken               []byte

	GlobalLimit, ProjectLimit int
	ProjectLimits             map[string]int
	Heartbeat, Sweep          time.Duration
	// Forge is where the operator reaches the forge for the merge requests.
	Forge ForgeSettings
	// Gate is the token file of the gate account and the gated projects.
	Gate GateSettings
	// ForgeAdminTokenFile is NEXUS_OPERATOR_FORGE_ADMIN_TOKEN_FILE: the admin token of the forge, used to set the gate.
	ForgeAdminTokenFile string
}

// dockerGate gives the preparer that sets the gate on the forge, or nil when the gate cannot be set.
// An unreadable or empty token file is logged: the operator still serves, without the gate.
func dockerGate(cfg DockerConfig, merger *forgejo.Merger, readFile func(string) ([]byte, error), log *slog.Logger) *application.Preparer {
	if cfg.ForgeAdminTokenFile == "" || merger == nil {
		return nil
	}
	raw, err := readFile(cfg.ForgeAdminTokenFile)
	token := strings.TrimSpace(string(raw))
	if err == nil && token == "" {
		err = errEmptyToken
	}
	if err != nil {
		log.Warn("the admin token of the forge could not be read, no gate is set", "variable", "NEXUS_OPERATOR_FORGE_ADMIN_TOKEN_FILE", "cause", err)
		return nil
	}
	return &application.Preparer{
		Forge:        &forgejo.Admin{BaseURL: merger.BaseURL, Client: merger.Client, Token: token},
		GateProjects: cfg.Gate.Projects, Log: log,
	}
}

// parseDocker reads the settings of the docker engine. The required ones are named by the UsageError when one is missing.
func parseDocker(getenv func(string) string, readFile func(string) ([]byte, error)) (DockerConfig, error) {
	cfg := DockerConfig{
		Database: getenv("NEXUS_OPERATOR_DATABASE"), Socket: or(getenv("NEXUS_OPERATOR_DOCKER_SOCKET"), "/var/run/docker.sock"),
		RunnerImage: getenv("NEXUS_OPERATOR_RUNNER_IMAGE"), Runtime: strings.TrimSpace(getenv("NEXUS_OPERATOR_DOCKER_RUNTIME")),
		Network:  getenv("NEXUS_OPERATOR_DOCKER_NETWORK"),
		Endpoint: getenv("NEXUS_OPERATOR_ENDPOINT"), DashboardURL: getenv("NEXUS_OPERATOR_DASHBOARD_URL"),
		GRPCAddr: or(getenv("NEXUS_OPERATOR_GRPC_ADDR"), ":7443"), APIAddr: or(getenv("NEXUS_OPERATOR_API_ADDR"), ":8443"),
		CredentialsDir: strings.TrimSpace(getenv("NEXUS_OPERATOR_CREDENTIALS_DIR")),
	}
	cfg.Forge = parseForge(getenv)
	cfg.Gate = parseGate(getenv)
	cfg.ForgeAdminTokenFile = strings.TrimSpace(getenv("NEXUS_OPERATOR_FORGE_ADMIN_TOKEN_FILE"))
	cfg.ExecAddr = or(getenv("NEXUS_OPERATOR_EXEC_ADDR"), ":7444")
	if _, port, err := net.SplitHostPort(cfg.ExecAddr); err == nil {
		if host, _, err := net.SplitHostPort(cfg.Endpoint); err == nil {
			cfg.ExecEndpoint = "http://" + net.JoinHostPort(host, port)
		}
	}
	if path := strings.TrimSpace(getenv("NEXUS_OPERATOR_FORGE_CA_FILE")); path != "" {
		ca, err := readFile(path)
		if err != nil {
			return DockerConfig{}, &UsageError{Variable: "NEXUS_OPERATOR_FORGE_CA_FILE", Err: err}
		}
		cfg.ForgeCA = ca
	}
	for _, entry := range strings.Split(getenv("NEXUS_OPERATOR_PROJECTS"), ",") {
		name, repository, _ := strings.Cut(strings.TrimSpace(entry), "=")
		if name = strings.TrimSpace(name); name == "" {
			continue
		}
		if repository = strings.TrimSpace(repository); repository != "" {
			if _, err := domain.ParseRepository(repository); err != nil {
				return DockerConfig{}, &UsageError{Variable: "NEXUS_OPERATOR_PROJECTS", Err: err}
			}
		}
		cfg.Projects = append(cfg.Projects, domain.ProjectID(name))
		cfg.ProjectList = append(cfg.ProjectList, application.ProjectRepository{Name: name, Repository: repository})
	}
	projects := ""
	if len(cfg.Projects) > 0 {
		projects = "set"
	}
	for _, required := range []struct{ name, value string }{
		{"NEXUS_OPERATOR_DATABASE", cfg.Database}, {"NEXUS_OPERATOR_RUNNER_IMAGE", cfg.RunnerImage},
		{"NEXUS_OPERATOR_DOCKER_NETWORK", cfg.Network}, {"NEXUS_OPERATOR_ENDPOINT", cfg.Endpoint}, {"NEXUS_OPERATOR_PROJECTS", projects},
		{"NEXUS_OPERATOR_TOKEN_KEY_FILE", getenv("NEXUS_OPERATOR_TOKEN_KEY_FILE")}, {"NEXUS_OPERATOR_API_TOKEN_FILE", getenv("NEXUS_OPERATOR_API_TOKEN_FILE")},
	} {
		if required.value == "" {
			return DockerConfig{}, &UsageError{Variable: required.name}
		}
	}
	var err error
	if cfg.GlobalLimit, err = number(getenv, "NEXUS_OPERATOR_LIMIT_GLOBAL", 10); err != nil {
		return DockerConfig{}, err
	}
	if cfg.ProjectLimit, err = number(getenv, "NEXUS_OPERATOR_LIMIT_PER_PROJECT", 3); err != nil {
		return DockerConfig{}, err
	}
	if cfg.ProjectLimits, err = projectLimits(getenv("NEXUS_OPERATOR_LIMITS_PER_PROJECT")); err != nil {
		return DockerConfig{}, err
	}
	if cfg.Heartbeat, err = interval(getenv, "NEXUS_OPERATOR_HEARTBEAT", 10*time.Second); err != nil {
		return DockerConfig{}, err
	}
	if cfg.Sweep, err = interval(getenv, "NEXUS_OPERATOR_SWEEP", 10*time.Second); err != nil {
		return DockerConfig{}, err
	}
	if cfg.Sweep > time.Minute {
		return DockerConfig{}, &UsageError{Variable: "NEXUS_OPERATOR_SWEEP", Err: errSweepTooLong}
	}
	if cfg.TokenKey, cfg.APIToken, err = readKeys(getenv, readFile); err != nil {
		return DockerConfig{}, err
	}
	return cfg, nil
}

// readKeys reads the key that signs the tokens of the runs and the token of the API, from the files the variables name.
func readKeys(getenv func(string) string, readFile func(string) ([]byte, error)) (key, apiToken []byte, err error) {
	raw, err := readFile(getenv("NEXUS_OPERATOR_TOKEN_KEY_FILE"))
	if err != nil {
		return nil, nil, &UsageError{Variable: "NEXUS_OPERATOR_TOKEN_KEY_FILE", Err: err}
	}
	key = bytes.TrimRight(raw, "\r\n")
	if _, err := application.NewRunTokens(key); err != nil {
		return nil, nil, &UsageError{Variable: "NEXUS_OPERATOR_TOKEN_KEY_FILE", Err: err}
	}
	raw, err = readFile(getenv("NEXUS_OPERATOR_API_TOKEN_FILE"))
	if err != nil {
		return nil, nil, &UsageError{Variable: "NEXUS_OPERATOR_API_TOKEN_FILE", Err: err}
	}
	apiToken = bytes.TrimRight(raw, "\r\n")
	if len(apiToken) == 0 {
		return nil, nil, &UsageError{Variable: "NEXUS_OPERATOR_API_TOKEN_FILE", Err: errEmptyToken}
	}
	return key, apiToken, nil
}

// dockerAPIOptions are the options of the API on the docker engine: the list of the configured projects and, with a
// forge URL, the merge requests.
func dockerAPIOptions(cfg DockerConfig, log *slog.Logger) (httpapi.Options, error) {
	opts := httpapi.Options{Log: log, ProjectList: docker.ConfiguredProjects(cfg.ProjectList), GateProjects: cfg.Gate.Projects}
	forge, err := forgeAdapter(cfg.Forge, os.ReadFile)
	if err != nil {
		return httpapi.Options{}, err
	}
	opts.Merges = mergeService(forge, docker.CredentialFiles{Dir: cfg.CredentialsDir}, opts.ProjectList, cfg.Gate)
	return opts, nil
}

// runDocker runs the operator on the docker engine until ctx ends. It builds no Kubernetes client and reads no Kubernetes
// configuration. The schedule of the queue and the detection of the lost runs, which a controller drives on the cluster,
// run here on a timer.
func runDocker(ctx context.Context, cfg DockerConfig, log *slog.Logger) error {
	log.Warn("the operator runs on the docker engine, made for local development: the runs have no collector and no durable journal, and the flows of the runs and the API are not encrypted",
		"engine", EngineDocker, "projects", cfg.Projects)
	db, err := sqlite.Open(cfg.Database)
	if err != nil {
		return err
	}
	defer db.Close() //nolint:errcheck // the operator is stopping
	tokens, err := application.NewRunTokens(cfg.TokenKey)
	if err != nil {
		return err
	}
	executor := docker.NewExecutor(docker.Config{
		Socket: cfg.Socket, Image: cfg.RunnerImage, Runtime: cfg.Runtime, Network: cfg.Network, Endpoint: cfg.Endpoint, Heartbeat: cfg.Heartbeat,
		Credentials: docker.CredentialFiles{Dir: cfg.CredentialsDir}, ForgeCA: cfg.ForgeCA, ExecEndpoint: cfg.ExecEndpoint, Log: log,
	}, tokens)
	// A runtime asked and absent is a setting to fix: running the runs without the isolation asked is not an option.
	if err := executor.CheckRuntime(ctx); err != nil {
		var missing *docker.RuntimeMissingError
		if errors.As(err, &missing) {
			return &UsageError{Variable: "NEXUS_OPERATOR_DOCKER_RUNTIME", Err: err}
		}
		return err
	}
	if cfg.Runtime != "" {
		log.Info("the containers of the runs use the runtime set", "runtime", cfg.Runtime)
	}
	to := desk(cfg.DashboardURL, tokens)
	if to.client == nil {
		log.Warn("no dashboard address: the requests, the token reports and the state files of the runs stay unacknowledged", "variable", "NEXUS_OPERATOR_DASHBOARD_URL")
	}
	holder := &receiver{}
	plane := controlplane.NewServer(holder, controlplane.NewTokenAuth(tokens), log)
	deps := application.Deps{
		Runs: db.Runs(), Projects: docker.Projects(cfg.Projects), Executor: executor, Workloads: executor, Vault: db.Vault(), Usage: db.Usage(),
		Channel: plane, Requests: to.Requests, States: to.States, Reports: to.Reports, IDs: randomIDs{}, Clock: clockNow,
	}
	table, err := costprices.Load()
	if err != nil {
		return err
	}
	// A workstation prices no cluster time: the spend of a project is its tokens and their price.
	deps.Budgets, deps.Spending = db.Budgets(), newSpending(db.Usage(), db.Runs(), table, nil)
	withStacks(&deps, cfg, db, executor)
	if deps.Stacks == nil {
		log.Info("no folder of credentials: the runs with a stack are refused", "variable", "NEXUS_OPERATOR_CREDENTIALS_DIR")
	}
	op := application.New(application.Config{
		Limits:            domain.Limits{Global: cfg.GlobalLimit, DefaultPerProject: cfg.ProjectLimit, PerProject: perProject(cfg.ProjectLimits)},
		HeartbeatInterval: cfg.Heartbeat, Logger: log,
	}, deps)
	holder.op = op

	grpcListener, err := net.Listen("tcp", cfg.GRPCAddr)
	if err != nil {
		return err
	}
	reclaim(ctx, executor, db.Runs(), log)
	relay := &http.Server{Addr: cfg.ExecAddr, Handler: docker.NewExecRelay(executor, tokens), ReadHeaderTimeout: 10 * time.Second}
	grpcServer := grpc.NewServer()
	agentv1.RegisterControlPlaneServer(grpcServer, plane)
	apiOpts, err := dockerAPIOptions(cfg, log)
	if err != nil {
		return err
	}
	api := &http.Server{
		Addr: cfg.APIAddr, Handler: httpapi.NewHandler(op, httpapi.BearerToken(string(cfg.APIToken)), apiOpts),
		ReadHeaderTimeout: 10 * time.Second, ReadTimeout: time.Minute, IdleTimeout: 2 * time.Minute,
	}
	failed := make(chan error, 3)
	go func() { failed <- grpcServer.Serve(grpcListener) }()
	go func() {
		if err := relay.ListenAndServe(); !errors.Is(err, http.ErrServerClosed) {
			failed <- err
		}
	}()
	go func() {
		if err := api.ListenAndServe(); !errors.Is(err, http.ErrServerClosed) {
			failed <- err
		}
	}()
	go sweep(ctx, op, cfg.Sweep, log)
	go func() {
		if err := dockerGateAtStart(ctx, cfg, apiOpts.ProjectList, os.ReadFile, log); err != nil {
			log.Warn("the gate could not be set at the start", "cause", err)
		}
	}()
	log.Info("the operator serves", "grpc", cfg.GRPCAddr, "api", cfg.APIAddr, "exec", cfg.ExecAddr)

	select {
	case <-ctx.Done():
		err = nil
	case err = <-failed:
	}
	shutdown, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_ = api.Shutdown(shutdown) // the operator stops either way
	_ = relay.Close()          // an exec in progress ends with its stream
	grpcServer.GracefulStop()
	return err
}

// withStacks turns on the runs with a stack when the folder of the credentials is set: the stack is kept in the database,
// converted with the findings of the docker engine, and the credentials and the image of the project are checked first.
func withStacks(deps *application.Deps, cfg DockerConfig, db *sqlite.DB, executor *docker.Executor) {
	if cfg.CredentialsDir == "" {
		return
	}
	deps.Stacks, deps.Images = db.Stacks(), executor
	// UID and GID of the stacks are those of the owner of the clone (the user of the runner): a service run as them writes in
	// the clone, and the agent reads what it writes. The user of the host means nothing in the volume of the run.
	deps.Converter = docker.StackConverter{Next: compose.StackConverter{Env: map[string]string{"UID": "65532", "GID": "65532"}}}
	deps.Credentials = docker.CredentialFiles{Dir: cfg.CredentialsDir}
}

// leftovers is what the engine keeps of the runs.
type leftovers interface {
	Leftovers(ctx context.Context) ([]domain.RunID, error)
	Discard(ctx context.Context, project domain.ProjectID, id domain.RunID) error
}

// runFinder finds a stored run.
type runFinder interface {
	Find(ctx context.Context, id domain.RunID) (*domain.Run, bool, error)
}

// reclaim removes, at the start of the operator, what its closed runs left on the engine: a cleanup that an earlier
// operator did not finish. An open run keeps its containers, which its cleanup removes at its end; a run its database does
// not know belongs to another operator on the same engine (another chain, a test), and stays. It is a
// boundary: what fails is logged, and the objects keep the label of their run.
func reclaim(ctx context.Context, engine leftovers, runs runFinder, log *slog.Logger) {
	ids, err := engine.Leftovers(ctx)
	if err != nil {
		log.Warn("the leftovers of the runs could not be listed", "cause", err)
		return
	}
	for _, id := range ids {
		run, known, err := runs.Find(ctx, id)
		if err != nil {
			log.Warn("a run with leftovers could not be read", "run", id, "cause", err)
			continue
		}
		if !known || !run.State().IsTerminal() {
			continue // an open run keeps its own; an unknown one belongs to another operator on the same engine
		}
		if err := engine.Discard(ctx, run.Project(), id); err != nil {
			log.Warn("the leftovers of a run could not be removed", "run", id, "cause", err)
			continue
		}
		log.Info("leftovers of a closed run removed", "run", id)
	}
}

// sweeper is the part of the operator the timer drives.
type sweeper interface {
	Schedule(ctx context.Context) error
	DetectLost(ctx context.Context) ([]domain.RunID, error)
	EnforceBudgets(ctx context.Context) error
}

type sweepTooLongError struct{}

func (sweepTooLongError) Error() string {
	return "the sweep interval is above one minute, the budget caps would be checked too late; set one minute or less"
}

// errSweepTooLong keeps the cost the cluster spends between two budget passes small.
var errSweepTooLong error = sweepTooLongError{}

// sweep starts the queued runs a free place allows, marks lost the runs whose container is gone and enforces the budget
// caps, every interval.
func sweep(ctx context.Context, op sweeper, every time.Duration, log *slog.Logger) {
	ticker := time.NewTicker(every)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if err := op.Schedule(ctx); err != nil {
				log.Error("the queued runs could not be scheduled", "cause", err)
			}
			if _, err := op.DetectLost(ctx); err != nil {
				log.Error("the sweep for lost runs failed", "cause", err)
			}
			if err := op.EnforceBudgets(ctx); err != nil {
				log.Error("the budget pass failed", "cause", err)
			}
		}
	}
}
