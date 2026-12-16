package main

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"net"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"k8s.io/apimachinery/pkg/api/resource"

	costsdomain "github.com/gplanchat/susan/internal/costs/domain"
	"github.com/gplanchat/susan/internal/operator/application"
	"github.com/gplanchat/susan/internal/operator/domain"
	"github.com/gplanchat/susan/internal/operator/infrastructure/forgejo"
)

// UsageError reports a setting that is missing or malformed. The variable is a property; the message never repeats a value.
type UsageError struct {
	Variable string
	Err      error
}

func (*UsageError) Error() string   { return "A setting of the operator is missing or malformed." }
func (e *UsageError) Unwrap() error { return e.Err }

// Config is everything the operator reads from its environment.
type Config struct {
	AgentImage, Endpoint, TLSSecret string
	DashboardURL                    string
	Queue, ClusterQueue             string
	GlobalLimit, ProjectLimit       int
	Retries, TTL                    int32
	GRPCAddr                        string
	GRPCCert, GRPCKey, GRPCCA       string
	TokenKey                        []byte
	Namespace, ServiceAccount       string
	APIAddr, APICert, APIKey        string
	APIToken                        []byte
	ProjectLimits                   map[string]int
	AgentCPU, AgentMemory           resource.Quantity
	ControlPlanePort                int32
	Heartbeat, Sweep                time.Duration
	// Registry is the registry of the cluster as the nodes name it in image references (localhost:32000), RegistryURL where
	// the operator reaches it. Both or neither: without them, runtime.image is not checked before a run.
	Registry, RegistryURL string
	// Admin turns on the preparation of projects (POST /v1/projects); off without NEXUS_OPERATOR_ADMIN_TOKEN_FILE.
	Admin AdminSettings
	// Rates prices the cluster time of the runs in the spend of a month; nil when NEXUS_OPERATOR_CORE_HOUR_EUR and
	// NEXUS_OPERATOR_GIB_HOUR_EUR are both unset.
	Rates *costsdomain.Rates
	// Forge is where the operator reaches the forge for the merge requests.
	Forge ForgeSettings
	// Gate is the token file of the gate account and the gated projects.
	Gate GateSettings
}

// AdminSettings is what the preparation of projects needs: the admin token of its routes, the forge it administers with
// its own admin token, the owner of the repositories of the projects, and the issuer of the certificates of the agents.
type AdminSettings struct {
	Token      []byte
	ForgeURL   string
	ForgeToken []byte
	ForgeOwner string
	Issuer     string
	// RunnerImage is the current runner-flow image of the cluster, which the preparation of a repository writes in its
	// runtime section; empty: the preparation of repositories is off, that of projects stays on.
	RunnerImage string
}

// Enabled tells whether the preparation of projects is on.
func (a AdminSettings) Enabled() bool { return len(a.Token) > 0 }

func parseAdmin(getenv func(string) string, readFile func(string) ([]byte, error)) (AdminSettings, error) {
	file := getenv("NEXUS_OPERATOR_ADMIN_TOKEN_FILE")
	if file == "" {
		return AdminSettings{}, nil
	}
	a := AdminSettings{ForgeURL: getenv("NEXUS_OPERATOR_FORGE_URL"), ForgeOwner: getenv("NEXUS_OPERATOR_FORGE_OWNER"),
		Issuer: or(getenv("NEXUS_OPERATOR_ISSUER"), "nexus-ca"), RunnerImage: getenv("NEXUS_OPERATOR_RUNNER_IMAGE")}
	for _, required := range []struct{ name, value string }{
		{"NEXUS_OPERATOR_FORGE_URL", a.ForgeURL}, {"NEXUS_OPERATOR_FORGE_ADMIN_TOKEN_FILE", getenv("NEXUS_OPERATOR_FORGE_ADMIN_TOKEN_FILE")},
		{"NEXUS_OPERATOR_FORGE_OWNER", a.ForgeOwner},
	} {
		if required.value == "" {
			return AdminSettings{}, &UsageError{Variable: required.name}
		}
	}
	for _, t := range []struct {
		name string
		into *[]byte
	}{{"NEXUS_OPERATOR_ADMIN_TOKEN_FILE", &a.Token}, {"NEXUS_OPERATOR_FORGE_ADMIN_TOKEN_FILE", &a.ForgeToken}} {
		raw, err := readFile(getenv(t.name))
		if err != nil {
			return AdminSettings{}, &UsageError{Variable: t.name, Err: err}
		}
		if *t.into = bytes.TrimRight(raw, "\r\n"); len(*t.into) == 0 && t.name == "NEXUS_OPERATOR_ADMIN_TOKEN_FILE" {
			return AdminSettings{}, &UsageError{Variable: t.name, Err: errEmptyToken}
		}
	}
	// The admin token of the forge comes from the bootstrap Job, after the first start: until then the preparation is off.
	if len(a.ForgeToken) == 0 {
		return AdminSettings{}, nil
	}
	return a, nil
}

// ProvisionSettings is what "nexus-operator provision" reads: the names of the queues and of the operator's account, and
// the port of the control plane.
type ProvisionSettings struct {
	Queue, ClusterQueue, Namespace, ServiceAccount string
	ControlPlanePort                               int32
	ForgeNamespace                                 string
	ForgePort                                      int32 // HTTP port of the Forgejo container the runs clone from and push to
}

func parseProvision(getenv func(string) string) (ProvisionSettings, error) {
	p := ProvisionSettings{
		Queue: or(getenv("NEXUS_OPERATOR_QUEUE"), "runs"), ClusterQueue: or(getenv("NEXUS_OPERATOR_CLUSTER_QUEUE"), "nexus-cq"),
		Namespace: or(getenv("NEXUS_OPERATOR_NAMESPACE"), "nexus-system"), ServiceAccount: or(getenv("NEXUS_OPERATOR_SERVICE_ACCOUNT"), "nexus-operator"),
	}
	_, port, err := net.SplitHostPort(or(getenv("NEXUS_OPERATOR_GRPC_ADDR"), ":7443"))
	number, convErr := strconv.ParseUint(port, 10, 16)
	if err != nil || convErr != nil || number == 0 {
		return ProvisionSettings{}, &UsageError{Variable: "NEXUS_OPERATOR_GRPC_ADDR", Err: errNotAPort}
	}
	p.ControlPlanePort = int32(number)
	p.ForgeNamespace = or(getenv("NEXUS_OPERATOR_FORGE_NAMESPACE"), "nexus-forge")
	forge, err := strconv.ParseUint(or(getenv("NEXUS_OPERATOR_FORGE_PORT"), "3000"), 10, 16)
	if err != nil || forge == 0 {
		return ProvisionSettings{}, &UsageError{Variable: "NEXUS_OPERATOR_FORGE_PORT", Err: errNotAPort}
	}
	p.ForgePort = int32(forge)
	return p, nil
}

func parse(getenv func(string) string, readFile func(string) ([]byte, error)) (Config, error) {
	cfg := Config{
		AgentImage: getenv("NEXUS_OPERATOR_COLLECTOR_IMAGE"), Endpoint: getenv("NEXUS_OPERATOR_ENDPOINT"), DashboardURL: getenv("NEXUS_OPERATOR_DASHBOARD_URL"),
		TLSSecret: or(getenv("NEXUS_OPERATOR_TLS_SECRET"), "nexus-collector-tls"),
		Queue:     or(getenv("NEXUS_OPERATOR_QUEUE"), "runs"), ClusterQueue: or(getenv("NEXUS_OPERATOR_CLUSTER_QUEUE"), "nexus-cq"),
		GRPCAddr: or(getenv("NEXUS_OPERATOR_GRPC_ADDR"), ":7443"),
		GRPCCert: getenv("NEXUS_OPERATOR_GRPC_CERT"), GRPCKey: getenv("NEXUS_OPERATOR_GRPC_KEY"), GRPCCA: getenv("NEXUS_OPERATOR_GRPC_CA"),
		Namespace: or(getenv("NEXUS_OPERATOR_NAMESPACE"), "nexus-system"), ServiceAccount: or(getenv("NEXUS_OPERATOR_SERVICE_ACCOUNT"), "nexus-operator"),
		APIAddr: or(getenv("NEXUS_OPERATOR_API_ADDR"), ":8443"), APICert: getenv("NEXUS_OPERATOR_API_CERT"), APIKey: getenv("NEXUS_OPERATOR_API_KEY"),
		TTL: 86400,
	}
	for _, required := range []struct{ name, value string }{
		{"NEXUS_OPERATOR_COLLECTOR_IMAGE", cfg.AgentImage}, {"NEXUS_OPERATOR_ENDPOINT", cfg.Endpoint},
		{"NEXUS_OPERATOR_GRPC_CERT", cfg.GRPCCert}, {"NEXUS_OPERATOR_GRPC_KEY", cfg.GRPCKey}, {"NEXUS_OPERATOR_GRPC_CA", cfg.GRPCCA},
		{"NEXUS_OPERATOR_TOKEN_KEY_FILE", getenv("NEXUS_OPERATOR_TOKEN_KEY_FILE")},
		{"NEXUS_OPERATOR_API_CERT", cfg.APICert}, {"NEXUS_OPERATOR_API_KEY", cfg.APIKey}, {"NEXUS_OPERATOR_API_TOKEN_FILE", getenv("NEXUS_OPERATOR_API_TOKEN_FILE")},
	} {
		if required.value == "" {
			return Config{}, &UsageError{Variable: required.name}
		}
	}

	cfg.Registry, cfg.RegistryURL = getenv("NEXUS_OPERATOR_REGISTRY"), getenv("NEXUS_OPERATOR_REGISTRY_URL")
	switch {
	case cfg.Registry != "" && cfg.RegistryURL == "":
		return Config{}, &UsageError{Variable: "NEXUS_OPERATOR_REGISTRY_URL"}
	case cfg.Registry == "" && cfg.RegistryURL != "":
		return Config{}, &UsageError{Variable: "NEXUS_OPERATOR_REGISTRY"}
	}

	_, port, err := net.SplitHostPort(cfg.GRPCAddr)
	number64, convErr := strconv.ParseUint(port, 10, 16)
	if err != nil || convErr != nil || number64 == 0 {
		return Config{}, &UsageError{Variable: "NEXUS_OPERATOR_GRPC_ADDR", Err: errNotAPort}
	}
	cfg.ControlPlanePort = int32(number64)
	if cfg.GlobalLimit, err = number(getenv, "NEXUS_OPERATOR_LIMIT_GLOBAL", 10); err != nil {
		return Config{}, err
	}
	if cfg.ProjectLimit, err = number(getenv, "NEXUS_OPERATOR_LIMIT_PER_PROJECT", 3); err != nil {
		return Config{}, err
	}
	if cfg.ProjectLimits, err = projectLimits(getenv("NEXUS_OPERATOR_LIMITS_PER_PROJECT")); err != nil {
		return Config{}, err
	}
	if cfg.AgentCPU, err = quantity(getenv, "NEXUS_OPERATOR_COLLECTOR_CPU", "500m"); err != nil {
		return Config{}, err
	}
	if cfg.AgentMemory, err = quantity(getenv, "NEXUS_OPERATOR_COLLECTOR_MEMORY", "1Gi"); err != nil {
		return Config{}, err
	}
	retries, err := number(getenv, "NEXUS_OPERATOR_RETRIES", 2)
	if err != nil {
		return Config{}, err
	}
	cfg.Retries = int32(retries)
	if cfg.Heartbeat, err = interval(getenv, "NEXUS_OPERATOR_HEARTBEAT", 10*time.Second); err != nil {
		return Config{}, err
	}
	if cfg.Sweep, err = interval(getenv, "NEXUS_OPERATOR_SWEEP", 10*time.Second); err != nil {
		return Config{}, err
	}
	if cfg.Sweep > time.Minute {
		return Config{}, &UsageError{Variable: "NEXUS_OPERATOR_SWEEP", Err: errSweepTooLong}
	}

	key, err := readFile(getenv("NEXUS_OPERATOR_TOKEN_KEY_FILE"))
	if err != nil {
		return Config{}, &UsageError{Variable: "NEXUS_OPERATOR_TOKEN_KEY_FILE", Err: err}
	}
	cfg.TokenKey = bytes.TrimRight(key, "\r\n")
	if _, err := application.NewRunTokens(cfg.TokenKey); err != nil {
		return Config{}, &UsageError{Variable: "NEXUS_OPERATOR_TOKEN_KEY_FILE", Err: err}
	}
	apiToken, err := readFile(getenv("NEXUS_OPERATOR_API_TOKEN_FILE"))
	if err != nil {
		return Config{}, &UsageError{Variable: "NEXUS_OPERATOR_API_TOKEN_FILE", Err: err}
	}
	cfg.APIToken = bytes.TrimRight(apiToken, "\r\n")
	if len(cfg.APIToken) == 0 {
		return Config{}, &UsageError{Variable: "NEXUS_OPERATOR_API_TOKEN_FILE", Err: errEmptyToken}
	}
	if cfg.Admin, err = parseAdmin(getenv, readFile); err != nil {
		return Config{}, err
	}
	if cfg.Rates, err = clusterRates(getenv); err != nil {
		return Config{}, err
	}
	cfg.Forge = parseForge(getenv)
	cfg.Gate = parseGate(getenv)
	return cfg, nil
}

// clusterRates reads both cluster rates, or neither: one without the other names the missing variable.
func clusterRates(getenv func(string) string) (*costsdomain.Rates, error) {
	const coreVar, gibVar = "NEXUS_OPERATOR_CORE_HOUR_EUR", "NEXUS_OPERATOR_GIB_HOUR_EUR"
	core, gib := getenv(coreVar), getenv(gibVar)
	switch {
	case core == "" && gib == "":
		return nil, nil
	case gib == "":
		return nil, &UsageError{Variable: gibVar}
	case core == "":
		return nil, &UsageError{Variable: coreVar}
	}
	var r costsdomain.Rates
	var err error
	if r.CoreHour, err = costsdomain.ParseEuros(core); err != nil {
		return nil, &UsageError{Variable: coreVar, Err: err}
	}
	if r.GiBHour, err = costsdomain.ParseEuros(gib); err != nil {
		return nil, &UsageError{Variable: gibVar, Err: err}
	}
	return &r, nil
}

func or(value, fallback string) string {
	if value == "" {
		return fallback
	}
	return value
}

func number(getenv func(string) string, name string, fallback int) (int, error) {
	raw := getenv(name)
	if raw == "" {
		return fallback, nil
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n < 0 {
		return 0, &UsageError{Variable: name, Err: errNotANumber(err)}
	}
	return n, nil
}

func interval(getenv func(string) string, name string, fallback time.Duration) (time.Duration, error) {
	raw := getenv(name)
	if raw == "" {
		return fallback, nil
	}
	d, err := time.ParseDuration(raw)
	if err != nil || d <= 0 {
		return 0, &UsageError{Variable: name, Err: errNotADuration(err)}
	}
	return d, nil
}

type notANumberError struct{ cause error }

func (*notANumberError) Error() string   { return "the value is not a whole number of 0 or more" }
func (e *notANumberError) Unwrap() error { return e.cause }
func errNotANumber(cause error) error    { return &notANumberError{cause: cause} }

type notADurationError struct{ cause error }

func (*notADurationError) Error() string   { return "the value is not a duration above 0" }
func (e *notADurationError) Unwrap() error { return e.cause }
func errNotADuration(cause error) error    { return &notADurationError{cause: cause} }

type notAPortError struct{}

func (*notAPortError) Error() string {
	return "the address must be host:port with a port from 1 to 65535"
}

var errNotAPort = &notAPortError{}

type emptyTokenError struct{}

func (*emptyTokenError) Error() string { return "the token file is empty" }

var errEmptyToken = &emptyTokenError{}

// projectLimits reads "project=limit,project=limit".
func projectLimits(raw string) (map[string]int, error) {
	if strings.TrimSpace(raw) == "" {
		return nil, nil
	}
	limits := map[string]int{}
	for _, pair := range strings.Split(raw, ",") {
		name, value, ok := strings.Cut(strings.TrimSpace(pair), "=")
		n, err := strconv.Atoi(value)
		if _, dup := limits[name]; !ok || name == "" || err != nil || n < 0 || dup {
			return nil, &UsageError{Variable: "NEXUS_OPERATOR_LIMITS_PER_PROJECT", Err: &notALimitError{}}
		}
		limits[name] = n
	}
	return limits, nil
}

type notALimitError struct{}

func (*notALimitError) Error() string {
	return "the value must be project=limit pairs, separated by commas, one per project"
}

// quantity reads a Kubernetes quantity such as 500m or 1Gi.
func quantity(getenv func(string) string, name, fallback string) (resource.Quantity, error) {
	q, err := resource.ParseQuantity(or(getenv(name), fallback))
	if err != nil {
		return resource.Quantity{}, &UsageError{Variable: name, Err: err}
	}
	return q, nil
}

// ForgeSettings is where the operator reaches the forge for the merge requests of the projects, on both engines and apart
// from the preparation of projects: NEXUS_OPERATOR_FORGE_URL and NEXUS_OPERATOR_FORGE_CA_FILE.
type ForgeSettings struct {
	URL, CAFile string
}

func parseForge(getenv func(string) string) ForgeSettings {
	return ForgeSettings{URL: strings.TrimSpace(getenv("NEXUS_OPERATOR_FORGE_URL")), CAFile: strings.TrimSpace(getenv("NEXUS_OPERATOR_FORGE_CA_FILE"))}
}

// forgeAdapter builds the client of the merge requests; an empty URL gives none, and the merge routes answer forge_unavailable.
func forgeAdapter(s ForgeSettings, readFile func(string) ([]byte, error)) (*forgejo.Merger, error) {
	if s.URL == "" {
		return nil, nil
	}
	transport := http.DefaultTransport.(*http.Transport).Clone()
	if s.CAFile != "" {
		pem, err := readFile(s.CAFile)
		if err != nil {
			return nil, &UsageError{Variable: "NEXUS_OPERATOR_FORGE_CA_FILE", Err: err}
		}
		pool := x509.NewCertPool()
		if !pool.AppendCertsFromPEM(pem) {
			return nil, &UsageError{Variable: "NEXUS_OPERATOR_FORGE_CA_FILE", Err: &noCertificateError{}}
		}
		transport.TLSClientConfig = &tls.Config{RootCAs: pool, MinVersion: tls.VersionTLS12}
	}
	return &forgejo.Merger{BaseURL: s.URL, Client: &http.Client{Transport: transport, Timeout: 10 * time.Second}}, nil
}

// noCertificateError tells that a CA file holds no PEM certificate.
type noCertificateError struct{}

func (*noCertificateError) Error() string {
	return "the file must hold at least one PEM certificate of the authority of the forge"
}

// mergeService is the service of the merge requests, or nil without a forge so that the routes answer forge_unavailable.
func mergeService(forge *forgejo.Merger, tokens application.ForgeTokens, projects application.ProjectSource, gate GateSettings) *application.Service {
	if forge == nil {
		return nil
	}
	return &application.Service{
		Forge: forge, Tokens: tokens, Projects: projects, Clock: time.Now, Sleep: sleep,
		GateToken: gateToken(gate.TokenFile, os.ReadFile), GateProjects: gate.Projects,
	}
}

// sleep waits d, or less when ctx ends first.
func sleep(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// GateSettings is the token file of the gate account (NEXUS_OPERATOR_GATE_TOKEN_FILE) and the gated projects
// (NEXUS_OPERATOR_GATE_PROJECTS), on both engines.
type GateSettings struct {
	TokenFile string
	Projects  []domain.ProjectID
}

// gateToken gives the token of the gate account, read from path at each call; nil for an empty path.
func gateToken(path string, readFile func(string) ([]byte, error)) func(context.Context) (string, error) {
	if path == "" {
		return nil
	}
	return func(context.Context) (string, error) {
		raw, err := readFile(path)
		if err != nil {
			return "", &application.GateTokenMissingError{Path: path, Err: err}
		}
		token := strings.TrimRight(string(raw), "\r\n")
		if token == "" {
			return "", &application.GateTokenMissingError{Path: path}
		}
		return token, nil
	}
}

// parseGate reads NEXUS_OPERATOR_GATE_TOKEN_FILE and NEXUS_OPERATOR_GATE_PROJECTS; entries are trimmed, empty ones dropped.
func parseGate(getenv func(string) string) GateSettings {
	g := GateSettings{TokenFile: strings.TrimSpace(getenv("NEXUS_OPERATOR_GATE_TOKEN_FILE"))}
	for _, p := range strings.Split(getenv("NEXUS_OPERATOR_GATE_PROJECTS"), ",") {
		if p = strings.TrimSpace(p); p != "" {
			g.Projects = append(g.Projects, domain.ProjectID(p))
		}
	}
	return g
}
