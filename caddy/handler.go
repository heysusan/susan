// Package nexusdashboard is the Caddy module that wires the runs hexagon and serves its API.
// It is the composition root: the only place where adapters meet the application.
package nexusdashboard

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/caddyserver/caddy/v2"
	"github.com/caddyserver/caddy/v2/caddyconfig/caddyfile"
	"github.com/caddyserver/caddy/v2/caddyconfig/httpcaddyfile"
	"github.com/caddyserver/caddy/v2/modules/caddyhttp"

	"github.com/gplanchat/susan/internal/runs/application"
	"github.com/gplanchat/susan/internal/runs/infrastructure/awfserve"
	"github.com/gplanchat/susan/internal/runs/infrastructure/awfstore"
	"github.com/gplanchat/susan/internal/runs/infrastructure/memory"
	"github.com/gplanchat/susan/internal/runs/infrastructure/mercure"
	"github.com/gplanchat/susan/internal/runs/infrastructure/operator"
	"github.com/gplanchat/susan/internal/runs/ui/httpapi"
	serversapp "github.com/gplanchat/susan/internal/servers/application"
	"github.com/gplanchat/susan/internal/servers/infrastructure/httpprobe"
	"github.com/gplanchat/susan/internal/servers/infrastructure/jsonfile"
	serversmemory "github.com/gplanchat/susan/internal/servers/infrastructure/memory"
	"github.com/gplanchat/susan/internal/servers/infrastructure/randomid"
	serversapi "github.com/gplanchat/susan/internal/servers/ui/httpapi"
)

const (
	defaultPollInterval = 2 * time.Second
	defaultIssuer       = "https://localhost"
	probeTimeout        = 2 * time.Second
)

func init() {
	caddy.RegisterModule(new(Handler))
	httpcaddyfile.RegisterHandlerDirective("nexus_dashboard", parseCaddyfile)
	httpcaddyfile.RegisterDirectiveOrder("nexus_dashboard", httpcaddyfile.Before, "respond")
}

// Handler serves the dashboard API and keeps the runs in step with the AWF states folder.
type Handler struct {
	// StatesDir is the AWF states folder, read and never written.
	StatesDir string `json:"states_dir,omitempty"`
	// MercureHubURL is where run events are published.
	MercureHubURL string `json:"mercure_hub_url,omitempty"`
	// MercureIssuer is the issuer the hub trusts for publisher tokens; "https://localhost" by default.
	MercureIssuer string `json:"mercure_issuer,omitempty"`
	// MercurePublisherSecret signs the token that authorizes publishing.
	MercurePublisherSecret string `json:"mercure_publisher_secret,omitempty"`
	// PollInterval is the time between two reads of the states folder; 2s by default.
	PollInterval caddy.Duration `json:"poll_interval,omitempty"`
	// ServersFile is the JSON file that keeps the registered AWF servers. Without it the list lives in memory
	// and is lost when Caddy stops.
	ServersFile string `json:"servers_file,omitempty"`
	// ServeTLS is how the dashboard talks to the awf serve servers: the client certificate it presents and the
	// authority that signs the certificate of the proxy in front of them. When it is set, http servers are refused.
	ServeTLS *ServeTLS `json:"serve_tls,omitempty"`
	// Operator declares the workflow operator whose runs are shown too. Without it, no operator is read.
	Operator *Operator `json:"operator,omitempty"`
	// OTLPListen is the address where AWF sends its OpenTelemetry traces (OTLP gRPC). Without it, no port is opened.
	OTLPListen string `json:"otlp_listen,omitempty"`
	// OTLPTraceRetention is how long a trace without its root span is kept; 10m by default.
	OTLPTraceRetention caddy.Duration `json:"otlp_trace_retention,omitempty"`
	// OTLPMaxTraces bounds the traces held in memory; 1000 by default.
	OTLPMaxTraces int `json:"otlp_max_traces,omitempty"`
	// AwfServe declares the awf serve servers to follow, one per project, besides the ones registered through the API.
	AwfServe []ServeServer `json:"awf_serve,omitempty"`

	api      http.Handler
	mu       sync.Mutex
	stop     context.CancelFunc
	stopOTLP func()
	done     chan struct{}
}

func (*Handler) CaddyModule() caddy.ModuleInfo {
	return caddy.ModuleInfo{ID: "http.handlers.nexus_dashboard", New: func() caddy.Module { return new(Handler) }}
}

func (h *Handler) Provision(ctx caddy.Context) error {
	if h.PollInterval == 0 {
		h.PollInterval = caddy.Duration(defaultPollInterval)
	}
	if h.MercureIssuer == "" {
		h.MercureIssuer = defaultIssuer
	}
	log := ctx.Slogger()
	tlsConfig, err := h.ServeTLS.config()
	if err != nil {
		return err
	}

	repo := memory.NewRepository()
	publisher := mercure.New(h.MercureHubURL, []byte(h.MercurePublisherSecret), h.MercureIssuer, &http.Client{Timeout: 5 * time.Second})
	var registry serversapp.Registry = serversmemory.NewRegistry()
	if h.ServersFile != "" {
		registry = jsonfile.New(h.ServersFile)
	} else {
		log.Warn("the registered AWF servers are kept in memory: set servers_file to keep them across restarts")
	}

	// The runs come from the states folder, then from every registered awf serve; the first source is the most trusted.
	directory := serveDirectory{registry: registry, declared: h.declared()}
	sources := []application.RunSource{
		application.Named("states", awfstore.New(h.StatesDir, log)),
		application.Named("serve", awfserve.New(directory, log, awfserve.WithTLS(tlsConfig))),
	}
	var disabled []string
	if h.Operator != nil { // last: for a run several sources report, the operator is the least trusted
		operatorTLS, err := h.Operator.check()
		if err != nil {
			return err
		}
		var opts []operator.Option
		if operatorTLS != nil {
			opts = append(opts, operator.WithTLS(operatorTLS))
		}
		sources = append(sources, application.Named("operator", operator.New(h.Operator.Address, h.Operator.TokenFile, log, opts...)))
	} else {
		disabled = append(disabled, "operator")
	}
	if err := h.validateSources(); err != nil {
		return err
	}
	receiver, stopOTLP, err := h.startOTLP(log)
	if err != nil {
		return err
	}
	if receiver == nil {
		disabled = append([]string{"otlp"}, disabled...)
	} else { // after the serve servers, before the operator: its outcome is never known
		sources = append(sources[:2], append([]application.RunSource{application.Named("otlp", receiver)}, sources[2:]...)...)
	}
	h.mu.Lock()
	h.stopOTLP = stopOTLP
	h.mu.Unlock()
	source := application.NewMergedSource(sources...).WithDisabled(disabled...)
	sync := application.NewSyncRuns(source, repo, publisher, time.Now)
	workflows := application.NewGetRunWorkflow(repo, awfserve.NewDefinitions(directory, awfserve.DefinitionsWithTLS(tlsConfig)))
	runsAPI := httpapi.NewServer(application.NewListRuns(repo), application.NewGetRun(repo), workflows, sync, time.Now, log).Handler()
	serversAPI := serversapi.NewServer(
		serversapp.NewListServers(registry, httpprobe.New(probeTimeout, httpprobe.WithTLS(tlsConfig)), time.Now),
		serversapp.NewRegisterServer(registry, randomid.New, time.Now),
		serversapp.NewRemoveServer(registry),
		log,
	).Handler()

	// Each context serves its own routes of api/openapi.yaml; this is the only place that knows both.
	mux := http.NewServeMux()
	mux.Handle("/servers", serversAPI)
	mux.Handle("/servers/", serversAPI)
	mux.Handle("/", runsAPI)
	h.api = mux

	runCtx, stop := context.WithCancel(ctx)
	h.mu.Lock()
	h.stop, h.done = stop, make(chan struct{})
	h.mu.Unlock()
	go h.poll(runCtx, sync, log, h.done)
	return nil
}

func (h *Handler) Validate() error {
	switch {
	case h.StatesDir == "":
		return errNoStatesDir
	case h.MercureHubURL == "":
		return errNoHubURL
	case h.MercurePublisherSecret == "":
		return errNoSecret
	case h.PollInterval < 0:
		return errBadInterval
	case strings.HasSuffix(h.ServersFile, "/"): // a folder, not a file
		return errBadServersFile
	}
	if err := h.ServeTLS.validate(); err != nil {
		return err
	}
	if err := h.validateSources(); err != nil {
		return err
	}
	return h.Operator.validate()
}

// Cleanup stops the synchronization; Caddy calls it when the configuration is replaced.
func (h *Handler) Cleanup() error {
	h.mu.Lock()
	stop, done, stopOTLP := h.stop, h.done, h.stopOTLP
	h.stop, h.done, h.stopOTLP = nil, nil, nil
	h.mu.Unlock()
	if stopOTLP != nil {
		stopOTLP()
	}
	if stop != nil {
		stop()
		<-done
	}
	return nil
}

func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request, _ caddyhttp.Handler) error {
	h.api.ServeHTTP(w, r)
	return nil
}

// poll is the worker loop, a boundary: a failed read is logged and retried at the next tick.
// The first successful read loads the history without publishing it.
func (h *Handler) poll(ctx context.Context, sync *application.SyncRuns, log *slog.Logger, done chan<- struct{}) {
	defer close(done)
	bootstrapped, failing := false, false
	ticker := time.NewTicker(time.Duration(h.PollInterval))
	defer ticker.Stop()
	for {
		var err error
		if bootstrapped {
			err = sync.Execute(ctx)
		} else {
			err = sync.Bootstrap(ctx)
			bootstrapped = sync.Status().Available
		}
		switch {
		case err != nil && !failing:
			log.Warn("AWF synchronization failed", "error", err)
		case err != nil:
			log.Debug("AWF synchronization still failing", "error", err)
		case failing:
			log.Info("AWF synchronization recovered")
		}
		failing = err != nil

		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

// UnmarshalCaddyfile reads:
//
//	nexus_dashboard {
//		states_dir <path>
//		mercure_hub_url <url>
//		mercure_issuer <issuer>
//		mercure_publisher_secret <secret>
//		poll_interval <duration>
//		servers_file <path>
//		serve_tls {
//			ca <path>
//			client_cert <path>
//			client_key <path>
//		}
//		operator {
//			address <https url>
//			token_file <path>
//			ca <path>
//		}
//		otlp_listen <host:port>
//		otlp_trace_retention <duration>
//		otlp_max_traces <number>
//		awf_serve <url> <project>
//	}
func (h *Handler) UnmarshalCaddyfile(d *caddyfile.Dispenser) error {
	d.Next() // the directive name
	if d.NextArg() {
		return d.ArgErr()
	}
	for nesting := d.Nesting(); d.NextBlock(nesting); {
		switch d.Val() {
		case "states_dir":
			if !d.AllArgs(&h.StatesDir) {
				return d.ArgErr()
			}
		case "mercure_hub_url":
			if !d.AllArgs(&h.MercureHubURL) {
				return d.ArgErr()
			}
		case "mercure_issuer":
			if !d.AllArgs(&h.MercureIssuer) {
				return d.ArgErr()
			}
		case "mercure_publisher_secret":
			if !d.AllArgs(&h.MercurePublisherSecret) {
				return d.ArgErr()
			}
		case "servers_file":
			if !d.AllArgs(&h.ServersFile) {
				return d.ArgErr()
			}
		case "serve_tls":
			if d.NextArg() {
				return d.ArgErr()
			}
			h.ServeTLS = &ServeTLS{}
			for inner := d.Nesting(); d.NextBlock(inner); {
				var target *string
				switch d.Val() {
				case "ca":
					target = &h.ServeTLS.CA
				case "client_cert":
					target = &h.ServeTLS.ClientCert
				case "client_key":
					target = &h.ServeTLS.ClientKey
				default:
					return d.Err("this directive is not known by serve_tls; the known ones are ca, client_cert and client_key")
				}
				if !d.AllArgs(target) {
					return d.ArgErr()
				}
			}
		case "operator":
			if d.NextArg() {
				return d.ArgErr()
			}
			h.Operator = &Operator{}
			for inner := d.Nesting(); d.NextBlock(inner); {
				var target *string
				switch d.Val() {
				case "address":
					target = &h.Operator.Address
				case "token_file":
					target = &h.Operator.TokenFile
				case "ca":
					target = &h.Operator.CA
				default:
					return d.Err("this directive is not known by operator; the known ones are address, token_file and ca")
				}
				if !d.AllArgs(target) {
					return d.ArgErr()
				}
			}
		case "otlp_listen":
			if !d.AllArgs(&h.OTLPListen) {
				return d.ArgErr()
			}
		case "otlp_trace_retention":
			var raw string
			if !d.AllArgs(&raw) {
				return d.ArgErr()
			}
			retention, err := caddy.ParseDuration(raw)
			if err != nil || retention <= 0 {
				return errors.Join(errOTLPBadRetention, err)
			}
			h.OTLPTraceRetention = caddy.Duration(retention)
		case "otlp_max_traces":
			var raw string
			if !d.AllArgs(&raw) {
				return d.ArgErr()
			}
			n, err := strconv.Atoi(raw)
			if err != nil || n <= 0 {
				return errors.Join(errOTLPBadMax, err)
			}
			h.OTLPMaxTraces = n
		case "awf_serve":
			var s ServeServer
			if !d.AllArgs(&s.Address, &s.Project) || s.Project == "" {
				return d.ArgErr()
			}
			h.AwfServe = append(h.AwfServe, s)
		case "poll_interval":
			var raw string
			if !d.AllArgs(&raw) {
				return d.ArgErr()
			}
			interval, err := caddy.ParseDuration(raw)
			if err != nil || interval <= 0 {
				return errors.Join(errBadInterval, err)
			}
			h.PollInterval = caddy.Duration(interval)
		default:
			return d.Err("this directive is not known by nexus_dashboard; the known ones are states_dir, mercure_hub_url, mercure_issuer, mercure_publisher_secret, poll_interval, servers_file, serve_tls, operator, otlp_listen, otlp_trace_retention, otlp_max_traces and awf_serve")
		}
	}
	return nil
}

func parseCaddyfile(h httpcaddyfile.Helper) (caddyhttp.MiddlewareHandler, error) {
	var handler Handler
	err := handler.UnmarshalCaddyfile(h.Dispenser)
	return &handler, err
}

var (
	_ caddy.Provisioner           = (*Handler)(nil)
	_ caddy.Validator             = (*Handler)(nil)
	_ caddy.CleanerUpper          = (*Handler)(nil)
	_ caddyhttp.MiddlewareHandler = (*Handler)(nil)
	_ caddyfile.Unmarshaler       = (*Handler)(nil)
)

// serveDirectory tells the runs context which awf serve servers to follow, from the servers that are registered.
// It is the one place where the two contexts meet: neither imports the other.
type serveDirectory struct {
	registry serversapp.Registry
	declared []application.ServeTarget // the awf_serve directives
}

func (d serveDirectory) Targets(ctx context.Context) ([]application.ServeTarget, error) {
	servers, err := d.registry.List(ctx)
	if err != nil {
		return nil, err
	}
	targets := append(make([]application.ServeTarget, 0, len(d.declared)+len(servers)), d.declared...)
	for _, s := range servers {
		targets = append(targets, application.ServeTarget{Project: string(s.Name()), Address: s.Address().String()})
	}
	return targets, nil
}
