package main

import (
	"bytes"
	"errors"
	"net/url"
	"strconv"
	"strings"
	"time"

	costsdomain "github.com/gplanchat/susan/internal/costs/domain"
	opapp "github.com/gplanchat/susan/internal/operator/application"
	"github.com/gplanchat/susan/internal/projects/domain"
	"github.com/gplanchat/susan/internal/runs/ui/webui"
)

// UsageError reports a setting that is missing or malformed. The variable is a property; the message never repeats a value.
type UsageError struct {
	Variable string
	Err      error
}

func (*UsageError) Error() string   { return "A setting of the dashboard is missing or malformed." }
func (e *UsageError) Unwrap() error { return e.Err }

var (
	errNotADuration     = errors.New("not a positive duration")
	errNotANumber       = errors.New("not a positive number")
	errBadDelays        = errors.New("expected kind=duration pairs")
	errUnknownEdition   = errors.New("expected solo or nexus")
	errNotAnAbsoluteURL = errors.New("expected an absolute URL with a scheme and a host")
	errRateMissing      = errors.New("expected both cluster rates or neither")
	// errUnknownChangeSource and errNoForgeFiles are the causes of a UsageError on NEXUS_DASHBOARD_CHANGE_SOURCE.
	errUnknownChangeSource = errors.New("expected repo-dir or forge")
	errNoForgeFiles        = errors.New("forge needs FORGEJO_URL and its token: the validation reads the files of the change there")
)

// changeSource is where « Prêt » validates the change of an item (NEXUS_DASHBOARD_CHANGE_SOURCE).
type changeSource string

const (
	// changeSourceRepoDir validates every change in the working copy NEXUS_DASHBOARD_REPO_DIR, on the branch checked out
	// there: Solo, where the forge is optional.
	changeSourceRepoDir changeSource = "repo-dir"
	// changeSourceForge validates the change in the repository of the item on the forge, at the head of the stack branch.
	changeSourceForge changeSource = "forge"
)

// Config is everything nexus-dashboard reads from its environment. The secrets come from files (a mounted Secret), never from the
// variables themselves.
type Config struct {
	Addr, DatabasePath, BaseURL, WebDir string
	Edition                             webui.Edition // NEXUS_DASHBOARD_EDITION: solo (the default) or nexus

	OperatorURL, OperatorCA string
	OperatorBase            *url.URL // NEXUS_OPERATOR_URL parsed at startup; its path is the prefix of the relayed routes
	// OperatorPlaintext accepts an http address of the operator (NEXUS_OPERATOR_PLAINTEXT=true): the docker engine under
	// Docker Compose serves its API in clear.
	OperatorPlaintext bool
	OperatorToken     []byte
	OperatorTokenFile string        // the same token, by path: the runs source reads it again at each synchronization
	Poll              time.Duration // interval at which the runs are read from the operator
	TokenKey          []byte        // the key of the operator: the dashboard checks the tokens of the runs with it
	ClientToken       []byte        // NEXUS_DASHBOARD_CLIENT_TOKEN_FILE: the token that susan presents to the dashboard

	StackBranch  string        // branch whose head holds the stack of a project at the start of a run; "main" when empty
	Refresh      time.Duration // interval of the forge catch-up
	ExpireEvery  time.Duration // interval of the check of the deadlines
	ChangeSource changeSource  // NEXUS_DASHBOARD_CHANGE_SOURCE: where « Prêt » validates a change; repo-dir when unset
	RepoDir      string        // repository that holds openspec/changes, for the validation of a change with repo-dir
	WorkflowDirs []string      // folders of <name>.yaml, from which the workflow of a run of the operator is read; none: none is readable
	Delays       map[domain.RequestKind]time.Duration
	AgentTickets int

	NtfyURL, NtfyTopic string
	NtfyToken          []byte

	MercureURL, MercureIssuer string
	MercureSecret             []byte
	HubURL                    string // NEXUS_DASHBOARD_HUB_URL: the public address of the Mercure hub served to the pages; empty: /.well-known/mercure
	// ForgePublicURL is NEXUS_DASHBOARD_FORGE_PUBLIC_URL, else FORGEJO_URL: the address of the forge served to the pages for
	// their links; empty without forge.
	ForgePublicURL string

	Rates *costsdomain.Rates // NEXUS_DASHBOARD_CORE_HOUR_EUR and NEXUS_DASHBOARD_GIB_HOUR_EUR; nil when both are unset

	SSO       bool     // NEXUS_DASHBOARD_SSO: the dashboard sits behind the Forgejo sign-in; false when unset
	Acceptors []string // NEXUS_DASHBOARD_ACCEPTORS: the acceptors of a gated project, comma-separated; none when unset
	// RunnerImage is the current runner-flow image of the cluster (NEXUS_DASHBOARD_RUNNER_IMAGE), which the readiness of a
	// repository compares runtime.image with; empty: no readiness.
	RunnerImage string
}

// InvalidSSOSettingError reports a value of NEXUS_DASHBOARD_SSO other than true, false or empty. The value is a property.
type InvalidSSOSettingError struct{ Value string }

func (*InvalidSSOSettingError) Error() string { return "NEXUS_DASHBOARD_SSO must be true or false." }

func parse(getenv func(string) string, readFile func(string) ([]byte, error)) (Config, error) {
	cfg := Config{
		Addr: or(getenv("NEXUS_DASHBOARD_ADDR"), ":8090"), DatabasePath: getenv("NEXUS_DASHBOARD_DB"), BaseURL: getenv("NEXUS_DASHBOARD_BASE_URL"),
		WebDir: getenv("NEXUS_DASHBOARD_WEB_DIR"), OperatorURL: getenv("NEXUS_OPERATOR_URL"), OperatorCA: getenv("NEXUS_OPERATOR_CA"), OperatorTokenFile: getenv("NEXUS_OPERATOR_API_TOKEN_FILE"), OperatorPlaintext: getenv("NEXUS_OPERATOR_PLAINTEXT") == "true",
		RepoDir: or(getenv("NEXUS_DASHBOARD_REPO_DIR"), "."), StackBranch: getenv("NEXUS_DASHBOARD_STACK_BRANCH"), RunnerImage: getenv("NEXUS_DASHBOARD_RUNNER_IMAGE"), NtfyURL: getenv("NTFY_URL"), NtfyTopic: getenv("NTFY_TOPIC"),
		MercureURL: getenv("MERCURE_URL"), MercureIssuer: or(getenv("MERCURE_ISSUER"), "nexus-dashboard"),
		HubURL: getenv("NEXUS_DASHBOARD_HUB_URL"), ForgePublicURL: or(getenv("NEXUS_DASHBOARD_FORGE_PUBLIC_URL"), getenv("FORGEJO_URL")),
	}
	for _, s := range []struct{ name, value string }{
		{"NEXUS_DASHBOARD_DB", cfg.DatabasePath}, {"NEXUS_DASHBOARD_BASE_URL", cfg.BaseURL}, {"NEXUS_OPERATOR_URL", cfg.OperatorURL},
	} {
		if s.value == "" {
			return Config{}, &UsageError{Variable: s.name}
		}
	}
	base, err := url.Parse(cfg.OperatorURL)
	if err != nil || base.Scheme == "" || base.Host == "" {
		return Config{}, &UsageError{Variable: "NEXUS_OPERATOR_URL", Err: errors.Join(errNotAnAbsoluteURL, err)}
	}
	cfg.OperatorBase = base
	cfg.WorkflowDirs = list(getenv("NEXUS_DASHBOARD_WORKFLOW_DIRS"))
	cfg.Acceptors = list(getenv("NEXUS_DASHBOARD_ACCEPTORS"))
	switch e := webui.Edition(or(getenv("NEXUS_DASHBOARD_EDITION"), string(webui.Solo))); e {
	case webui.Solo, webui.Nexus:
		cfg.Edition = e
	default:
		return Config{}, &UsageError{Variable: "NEXUS_DASHBOARD_EDITION", Err: errUnknownEdition}
	}
	switch source := changeSource(or(getenv("NEXUS_DASHBOARD_CHANGE_SOURCE"), string(changeSourceRepoDir))); source {
	case changeSourceRepoDir, changeSourceForge:
		cfg.ChangeSource = source
	default:
		return Config{}, &UsageError{Variable: "NEXUS_DASHBOARD_CHANGE_SOURCE", Err: errUnknownChangeSource}
	}
	if cfg.Refresh, err = duration(getenv, "NEXUS_DASHBOARD_REFRESH", time.Minute); err != nil {
		return Config{}, err
	}
	if cfg.Poll, err = duration(getenv, "NEXUS_DASHBOARD_POLL", 5*time.Second); err != nil {
		return Config{}, err
	}
	if cfg.ExpireEvery, err = duration(getenv, "NEXUS_DASHBOARD_EXPIRE_EVERY", time.Minute); err != nil {
		return Config{}, err
	}
	if cfg.AgentTickets, err = number(getenv, "NEXUS_DASHBOARD_AGENT_TICKETS", 5); err != nil {
		return Config{}, err
	}
	if cfg.Delays, err = delays(getenv("NEXUS_DASHBOARD_DELAYS")); err != nil {
		return Config{}, &UsageError{Variable: "NEXUS_DASHBOARD_DELAYS", Err: err}
	}
	for _, f := range []struct {
		env      string
		dst      *[]byte
		required bool
	}{
		{"NEXUS_OPERATOR_API_TOKEN_FILE", &cfg.OperatorToken, true}, {"NEXUS_OPERATOR_TOKEN_KEY_FILE", &cfg.TokenKey, true},
		{"NEXUS_DASHBOARD_CLIENT_TOKEN_FILE", &cfg.ClientToken, true},
		{"NTFY_TOKEN_FILE", &cfg.NtfyToken, false}, {"MERCURE_PUBLISHER_SECRET_FILE", &cfg.MercureSecret, false},
	} {
		path := getenv(f.env)
		if path == "" {
			if f.required {
				return Config{}, &UsageError{Variable: f.env}
			}
			continue
		}
		raw, err := readFile(path)
		if err != nil {
			return Config{}, &UsageError{Variable: f.env, Err: err}
		}
		*f.dst = bytes.TrimRight(raw, "\r\n")
		if f.required && len(*f.dst) == 0 {
			return Config{}, &UsageError{Variable: f.env}
		}
	}
	if _, err := opapp.NewRunTokens(cfg.TokenKey); err != nil {
		return Config{}, &UsageError{Variable: "NEXUS_OPERATOR_TOKEN_KEY_FILE", Err: err}
	}
	if cfg.MercureURL != "" && len(cfg.MercureSecret) == 0 {
		return Config{}, &UsageError{Variable: "MERCURE_PUBLISHER_SECRET_FILE"}
	}
	if cfg.Rates, err = rates(getenv); err != nil {
		return Config{}, err
	}
	switch raw := getenv("NEXUS_DASHBOARD_SSO"); raw {
	case "true":
		cfg.SSO = true
	case "", "false":
	default:
		return Config{}, &InvalidSSOSettingError{Value: raw}
	}
	return cfg, nil
}

// list splits a comma-separated value, trims each entry and drops the empty ones.
func list(raw string) []string {
	var out []string
	for _, v := range strings.Split(raw, ",") {
		if v = strings.TrimSpace(v); v != "" {
			out = append(out, v)
		}
	}
	return out
}

// rates reads both cluster rates, or neither: one without the other names the missing variable.
func rates(getenv func(string) string) (*costsdomain.Rates, error) {
	const coreVar, gibVar = "NEXUS_DASHBOARD_CORE_HOUR_EUR", "NEXUS_DASHBOARD_GIB_HOUR_EUR"
	core, gib := getenv(coreVar), getenv(gibVar)
	switch {
	case core == "" && gib == "":
		return nil, nil
	case gib == "":
		return nil, &UsageError{Variable: gibVar, Err: errRateMissing}
	case core == "":
		return nil, &UsageError{Variable: coreVar, Err: errRateMissing}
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
	if value != "" {
		return value
	}
	return fallback
}

func duration(getenv func(string) string, name string, fallback time.Duration) (time.Duration, error) {
	raw := getenv(name)
	if raw == "" {
		return fallback, nil
	}
	d, err := time.ParseDuration(raw)
	if err != nil || d <= 0 {
		return 0, &UsageError{Variable: name, Err: errors.Join(errNotADuration, err)}
	}
	return d, nil
}

func number(getenv func(string) string, name string, fallback int) (int, error) {
	raw := getenv(name)
	if raw == "" {
		return fallback, nil
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n <= 0 {
		return 0, &UsageError{Variable: name, Err: errors.Join(errNotANumber, err)}
	}
	return n, nil
}

// delays reads "decision=4h,validation=24h,failure-triage=2h". A kind left out keeps its default.
// ponytail: the delays come from the environment until `.awf/factory.json` gets its requests section.
func delays(raw string) (map[domain.RequestKind]time.Duration, error) {
	out := map[domain.RequestKind]time.Duration{domain.Decision: 4 * time.Hour, domain.Validation: 24 * time.Hour, domain.FailureTriage: 2 * time.Hour}
	if strings.TrimSpace(raw) == "" {
		return out, nil
	}
	for _, pair := range strings.Split(raw, ",") {
		kind, value, ok := strings.Cut(strings.TrimSpace(pair), "=")
		d, err := time.ParseDuration(value)
		if !ok || err != nil || d <= 0 {
			return nil, errors.Join(errBadDelays, err)
		}
		k := domain.RequestKind(kind)
		if _, known := out[k]; !known {
			return nil, errBadDelays
		}
		out[k] = d
	}
	return out, nil
}
