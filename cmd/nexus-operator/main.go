// Command nexus-operator runs the controller of the forge: it turns WorkflowRun resources into Jobs, serves the stream
// the agents open, and follows the runs until they end. "nexus-operator provision <project>..." prepares the namespaces.
package main

import (
	"context"
	"crypto/tls"
	"errors"
	costprices "github.com/gplanchat/susan/internal/costs/infrastructure/prices"
	"log/slog"
	"net"
	"net/http"
	"os"
	"strings"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials"
	corev1 "k8s.io/api/core/v1"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/log/zap"
	"sigs.k8s.io/controller-runtime/pkg/manager"
	metricsserver "sigs.k8s.io/controller-runtime/pkg/metrics/server"

	"github.com/gplanchat/susan/internal/agentproto/nexus/agent/v1"
	"github.com/gplanchat/susan/internal/operator/application"
	"github.com/gplanchat/susan/internal/operator/domain"
	"github.com/gplanchat/susan/internal/operator/infrastructure/compose"
	"github.com/gplanchat/susan/internal/operator/infrastructure/controlplane"
	"github.com/gplanchat/susan/internal/operator/infrastructure/dashboard"
	"github.com/gplanchat/susan/internal/operator/infrastructure/docker"
	"github.com/gplanchat/susan/internal/operator/infrastructure/forgejo"
	"github.com/gplanchat/susan/internal/operator/infrastructure/kube"
	"github.com/gplanchat/susan/internal/operator/infrastructure/registry"
	"github.com/gplanchat/susan/internal/operator/ui/httpapi"
)

func main() {
	log := slog.New(slog.NewJSONHandler(os.Stderr, nil))
	if len(os.Args) > 1 && os.Args[1] == "environment" {
		os.Exit(environmentCommand(context.Background(), os.Args[2:], os.Stdout, os.Stderr))
	}
	if len(os.Args) > 1 && os.Args[1] == "provision" {
		settings, err := parseProvision(os.Getenv)
		if err != nil {
			reportUsage(log, err)
			os.Exit(2)
		}
		ctrl.SetLogger(zap.New())
		os.Exit(provision(settings, ctrl.GetConfigOrDie(), os.Args[2:], log))
	}
	engine, err := parseEngine(os.Getenv)
	if err != nil {
		reportUsage(log, err)
		os.Exit(2)
	}
	if err := start(engine, os.Getenv, os.ReadFile, log); err != nil {
		var usage *UsageError
		if errors.As(err, &usage) {
			reportUsage(log, err)
			os.Exit(2)
		}
		log.Error("the operator stopped", "engine", engine, "cause", err)
		os.Exit(1)
	}
}

func reportUsage(log *slog.Logger, err error) {
	var usage *UsageError
	if errors.As(err, &usage) {
		var engine *unknownEngineError
		if errors.As(err, &engine) {
			log.Error("the operator cannot start", "variable", usage.Variable, "cause", errors.Unwrap(err), "allowed", engine.Allowed)
			return
		}
		var runtime *docker.RuntimeMissingError
		if errors.As(err, &runtime) {
			log.Error("the operator cannot start", "variable", usage.Variable, "cause", errors.Unwrap(err), "runtime", runtime.Runtime, "declared", runtime.Known)
			return
		}
		log.Error("the operator cannot start", "variable", usage.Variable, "cause", errors.Unwrap(err))
		return
	}
	log.Error("the operator cannot start", "cause", err)
}

// destinations are the ports of the operator that reach nexus-dashboard. Without an address they stay nil, and not a nil
// client: a nil pointer in an interface is not nil for the operator.
type destinations struct {
	Requests application.Requests
	States   application.StateFiles
	Reports  application.Reports
	client   *dashboard.Client
}

// desk builds the client of nexus-dashboard from its address, to which it adds the base path of the API.
func desk(address string, tokens *application.RunTokens) destinations {
	if address == "" {
		return destinations{}
	}
	client := &dashboard.Client{URL: strings.TrimRight(address, "/") + "/api", Tokens: operatorIdentity{tokens}}
	return destinations{Requests: client, States: client, Reports: client, client: client}
}

// operatorIdentity presents the operator itself to nexus-dashboard, and not the token that the pod of the run holds.
type operatorIdentity struct{ tokens *application.RunTokens }

func (o operatorIdentity) Token(run domain.RunID) string { return o.tokens.OperatorToken(run) }

// receiver gives the gRPC server the operator that is built after it: the server is the operator's agent channel.
type receiver struct{ op *application.Operator }

func (r *receiver) Receive(ctx context.Context, id domain.RunID, msg application.AgentMessage) (application.Receipt, error) {
	return r.op.Receive(ctx, id, msg)
}

func (r *receiver) StateFile(ctx context.Context, id domain.RunID) ([]byte, error) {
	return r.op.StateFile(ctx, id)
}

func run(cfg Config, rest ctrlConfig, log *slog.Logger) error {
	mgr, err := ctrl.NewManager(rest, managerOptions())
	if err != nil {
		return err
	}
	// Only the leader is ready: the Service then sends the agents and the callers of the API to the one pod that serves them.
	if err := mgr.AddReadyzCheck("leader", func(*http.Request) error {
		select {
		case <-mgr.Elected():
			return nil
		default:
			return errNotLeader
		}
	}); err != nil {
		return err
	}
	tokens, err := application.NewRunTokens(cfg.TokenKey)
	if err != nil {
		return err
	}
	reader, writer := mgr.GetAPIReader(), mgr.GetClient()
	issuer := kube.NewTokenSecrets(reader, writer, tokens)
	executor := kube.NewJobExecutor(reader, writer, kube.JobConfig{
		Image: cfg.AgentImage, QueueName: cfg.Queue, Endpoint: cfg.Endpoint, TLSSecret: cfg.TLSSecret,
		Retries: cfg.Retries, TTLSecondsAfterFinished: cfg.TTL, Heartbeat: cfg.Heartbeat,
		Resources: corev1.ResourceRequirements{Requests: corev1.ResourceList{corev1.ResourceCPU: cfg.AgentCPU, corev1.ResourceMemory: cfg.AgentMemory}},
	}, issuer)

	to := desk(cfg.DashboardURL, tokens)
	if to.client == nil {
		log.Warn("no dashboard address: the requests, the token reports and the state files of the runs stay unacknowledged", "variable", "NEXUS_OPERATOR_DASHBOARD_URL")
	}
	holder := &receiver{}
	plane := controlplane.NewServer(holder, controlplane.NewTokenAuth(tokens), log)
	table, err := costprices.Load()
	if err != nil {
		return err
	}
	usage := kube.NewUsageConfigMaps(reader, writer, log)
	parts := kube.Parts{
		Config: application.Config{
			Limits: domain.Limits{Global: cfg.GlobalLimit, DefaultPerProject: cfg.ProjectLimit, PerProject: perProject(cfg.ProjectLimits)}, HeartbeatInterval: cfg.Heartbeat, Logger: log,
		},
		Executor: executor, Reserver: executor, Access: executor, Converter: compose.NewStackConverter(), Channel: plane, Usage: usage, Requests: to.Requests, States: to.States, Reports: to.Reports, IDs: randomIDs{}, Clock: clockNow, Log: log,
		ModelNamespace: cfg.Namespace,
		Budgets:        kube.NewBudgetConfigMaps(reader, writer, log),
		Spending: func(runs application.RunRepository) application.Spending {
			return newSpending(usage, runs, table, cfg.Rates)
		},
	}
	if cfg.RegistryURL != "" {
		parts.Images = registry.New(cfg.Registry, cfg.RegistryURL, nil)
	}
	op, reconciler := kube.Wire(kube.Cluster{Reader: reader, Client: writer}, parts)
	holder.op = op

	if err := kube.Setup(mgr, reconciler, cfg.Sweep); err != nil {
		return err
	}
	tlsConfig, err := controlplane.ServerTLS(cfg.GRPCCert, cfg.GRPCKey, cfg.GRPCCA)
	if err != nil {
		return err
	}
	if err := mgr.Add(grpcRunnable(cfg.GRPCAddr, tlsConfig, plane)); err != nil {
		return err
	}
	clusterKey := kube.NewClusterModelCredential(reader, writer, cfg.Namespace)
	var prepared *application.Preparer
	opts, err := apiOptions(cfg, mgr.GetAPIReader(), clusterKey, func() (*application.Preparer, error) {
		p, err := projectPreparer(cfg.Admin, mgr, clusterKey, log)
		prepared = p
		return p, err
	}, log)
	if err != nil {
		return err
	}
	// The gate is set once the replica leads: the leader alone writes to the forge.
	if prepared != nil {
		if err := mgr.Add(manager.RunnableFunc(func(ctx context.Context) error {
			ensureGateAtStart(ctx, prepared, opts.ProjectList, log)
			return nil
		})); err != nil {
			return err
		}
	}
	api := httpapi.NewHandler(op, httpapi.BearerToken(string(cfg.APIToken)), opts)
	if err := mgr.Add(apiRunnable(cfg, api)); err != nil {
		return err
	}
	return mgr.Start(ctrl.SetupSignalHandler())
}

// managerOptions are the options of the manager. Its client reads the Secrets from the API server: a cache would watch every
// Secret of the cluster, a right the operator does not hold, and it holds list but not watch on the ConfigMaps.
func managerOptions() ctrl.Options {
	return ctrl.Options{
		Metrics:                metricsserver.Options{BindAddress: ":8080"},
		HealthProbeBindAddress: ":8081",
		LeaderElection:         true,
		LeaderElectionID:       "nexus-operator",
		Client:                 client.Options{Cache: &client.CacheOptions{DisableFor: []client.Object{&corev1.Secret{}, &corev1.ConfigMap{}}}},
	}
}

// apiOptions are the options of the HTTPS API: the list of the projects whatever the administration, the preparation and the
// key of the model of the cluster only when the administration is on.
func apiOptions(cfg Config, reader client.Reader, clusterKey application.ClusterModelCredential, preparer func() (*application.Preparer, error), log *slog.Logger) (httpapi.Options, error) {
	opts := httpapi.Options{Log: log, ProjectList: kube.NewProjectRegistry(reader, log), GateProjects: cfg.Gate.Projects}
	forge, err := forgeAdapter(cfg.Forge, os.ReadFile)
	if err != nil {
		return httpapi.Options{}, err
	}
	opts.Merges = mergeService(forge, kube.NewSecretCredentials(reader), opts.ProjectList, cfg.Gate)
	if !cfg.Admin.Enabled() {
		log.Warn("the preparation of projects is off: no admin token, or no admin token of the forge yet (bootstrap Job)",
			"variables", "NEXUS_OPERATOR_ADMIN_TOKEN_FILE,NEXUS_OPERATOR_FORGE_ADMIN_TOKEN_FILE")
		return opts, nil
	}
	p, err := preparer()
	if err != nil {
		return httpapi.Options{}, err
	}
	p.GateProjects = cfg.Gate.Projects
	opts.Projects, opts.Admin = p, httpapi.BearerToken(string(cfg.Admin.Token))
	opts.ModelCredential = &application.ModelCredentialAdmin{Store: clusterKey, Clock: clockNow}
	return opts, nil
}

// projectPreparer prepares the projects with a client that reads from the API server, not from the cache of the manager:
// the namespaces of new projects are not watched.
func projectPreparer(admin AdminSettings, mgr manager.Manager, clusterKey application.ClusterModelCredential, log *slog.Logger) (*application.Preparer, error) {
	settings, err := parseProvision(os.Getenv)
	if err != nil {
		return nil, err
	}
	c, err := client.New(mgr.GetConfig(), client.Options{Scheme: mgr.GetScheme()})
	if err != nil {
		return nil, err
	}
	cluster := kube.NewProjectCluster(c, provisionConfig(settings, admin.Issuer))
	forge := &forgejo.Admin{BaseURL: admin.ForgeURL, Token: string(admin.ForgeToken), RunnerImage: admin.RunnerImage}
	return &application.Preparer{Cluster: cluster, Forge: forge, Owner: admin.ForgeOwner, Log: log, ClusterKey: clusterKey, Setup: forge, PullRequests: forge}, nil
}

func provisionConfig(cfg ProvisionSettings, issuer string) kube.ProvisionConfig {
	return kube.ProvisionConfig{
		QueueName: cfg.Queue, ClusterQueue: cfg.ClusterQueue,
		Operator:     kube.ServiceAccountRef{Namespace: cfg.Namespace, Name: cfg.ServiceAccount},
		ControlPlane: kube.ControlPlaneRef{Namespace: cfg.Namespace, Port: cfg.ControlPlanePort},
		Forge:        kube.ForgeRef{Namespace: cfg.ForgeNamespace, Port: cfg.ForgePort},
		Issuer:       issuer,
	}
}

// apiRunnable serves the HTTPS API until the manager stops. No write timeout: the events of a followed run stay open.
func apiRunnable(cfg Config, handler http.Handler) manager.Runnable {
	return manager.RunnableFunc(func(ctx context.Context) error {
		server := &http.Server{Addr: cfg.APIAddr, Handler: handler, ReadHeaderTimeout: 10 * time.Second, ReadTimeout: time.Minute, IdleTimeout: 2 * time.Minute}
		go func() {
			<-ctx.Done()
			shutdown, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			_ = server.Shutdown(shutdown)
		}()
		if err := server.ListenAndServeTLS(cfg.APICert, cfg.APIKey); !errors.Is(err, http.ErrServerClosed) {
			return err
		}
		return nil
	})
}

// grpcRunnable serves the control plane until the manager stops. It runs on the leader only: a follower answers no agent.
func grpcRunnable(addr string, tlsConfig *tls.Config, plane *controlplane.Server) manager.Runnable {
	return manager.RunnableFunc(func(ctx context.Context) error {
		listener, err := net.Listen("tcp", addr)
		if err != nil {
			return err
		}
		server := grpc.NewServer(grpc.Creds(credentials.NewTLS(tlsConfig)))
		agentv1.RegisterControlPlaneServer(server, plane)
		go func() { <-ctx.Done(); server.GracefulStop() }()
		return server.Serve(listener)
	})
}

func provision(cfg ProvisionSettings, rest ctrlConfig, projects []string, log *slog.Logger) int {
	if len(projects) == 0 {
		log.Error("usage: nexus-operator provision <project>...")
		return 2
	}
	c, err := client.New(rest, client.Options{})
	if err != nil {
		log.Error("the cluster cannot be reached", "cause", err)
		return 1
	}
	p := kube.NewProvisioner(c, provisionConfig(cfg, or(os.Getenv("NEXUS_OPERATOR_ISSUER"), "nexus-ca")))
	status := 0
	for _, project := range projects {
		if err := p.Ensure(context.Background(), domain.ProjectID(project)); err != nil {
			log.Error("a project could not be prepared", "project", project, "cause", err)
			status = 1
			continue
		}
		log.Info("project prepared", "project", project)
	}
	return status
}

func perProject(limits map[string]int) map[domain.ProjectID]int {
	out := make(map[domain.ProjectID]int, len(limits))
	for name, limit := range limits {
		out[domain.ProjectID(name)] = limit
	}
	return out
}

type notLeaderError struct{}

func (*notLeaderError) Error() string { return "this replica is not the elected leader" }

var errNotLeader = &notLeaderError{}
