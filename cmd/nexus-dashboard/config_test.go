package main

import (
	"errors"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	costsdomain "github.com/gplanchat/susan/internal/costs/domain"
	"github.com/gplanchat/susan/internal/projects/domain"
	"github.com/gplanchat/susan/internal/runs/ui/webui"
)

var tokenKey = strings.Repeat("k", 32)

func env(extra map[string]string) func(string) string {
	values := map[string]string{
		"NEXUS_DASHBOARD_DB": "/var/lib/dashboard/db.sqlite", "NEXUS_DASHBOARD_BASE_URL": "https://dashboard.example", "NEXUS_OPERATOR_URL": "https://operator.example",
		"NEXUS_OPERATOR_API_TOKEN_FILE": "api-token", "NEXUS_OPERATOR_TOKEN_KEY_FILE": "token-key",
		"NEXUS_DASHBOARD_CLIENT_TOKEN_FILE": "client-token",
	}
	for k, v := range extra {
		values[k] = v
	}
	return func(k string) string { return values[k] }
}

func files(m map[string]string) func(string) ([]byte, error) {
	if m == nil {
		m = map[string]string{}
	}
	if _, set := m["token-key"]; !set {
		m["token-key"] = tokenKey + "\n"
	}
	if _, set := m["client-token"]; !set {
		m["client-token"] = "client-secret\n"
	}
	m["api-token"] = "operator-secret\n"
	return func(name string) ([]byte, error) {
		v, ok := m[name]
		if !ok {
			return nil, os.ErrNotExist
		}
		return []byte(v), nil
	}
}

func TestTheDefaultsAreSafeAndTheSecretsAreReadFromFilesWithoutTheirNewline(t *testing.T) {
	cfg, err := parse(env(nil), files(nil))

	if err != nil {
		t.Fatal(err)
	}
	if string(cfg.OperatorToken) != "operator-secret" || string(cfg.TokenKey) != tokenKey || cfg.Addr != ":8090" || cfg.AgentTickets != 5 {
		t.Errorf("réglages : %+v", cfg)
	}
	if cfg.Delays[domain.Decision] != 4*time.Hour || cfg.Delays[domain.Validation] != 24*time.Hour || cfg.Refresh != time.Minute {
		t.Errorf("délais : %v, rafraîchissement %v", cfg.Delays, cfg.Refresh)
	}
}

func TestAMissingRequiredSettingNamesItsVariableAndNeverItsValue(t *testing.T) {
	for _, name := range []string{"NEXUS_DASHBOARD_DB", "NEXUS_DASHBOARD_BASE_URL", "NEXUS_OPERATOR_URL", "NEXUS_OPERATOR_API_TOKEN_FILE", "NEXUS_OPERATOR_TOKEN_KEY_FILE"} {
		_, err := parse(env(map[string]string{name: ""}), files(nil))

		var usage *UsageError
		if !errors.As(err, &usage) || usage.Variable != name {
			t.Errorf("%s : %v", name, err)
		}
	}
}

func TestAShortTokenKeyIsRefused(t *testing.T) {
	_, err := parse(env(nil), files(map[string]string{"token-key": "short"}))

	var usage *UsageError
	if !errors.As(err, &usage) || usage.Variable != "NEXUS_OPERATOR_TOKEN_KEY_FILE" {
		t.Fatalf("erreur : %v", err)
	}
}

func TestDelaysAreOverriddenPerKindAndAMalformedOneIsRefused(t *testing.T) {
	cfg, err := parse(env(map[string]string{"NEXUS_DASHBOARD_DELAYS": "decision=30m, failure-triage=1h"}), files(nil))
	if err != nil || cfg.Delays[domain.Decision] != 30*time.Minute || cfg.Delays[domain.FailureTriage] != time.Hour || cfg.Delays[domain.Validation] != 24*time.Hour {
		t.Fatalf("délais : %v, %v", cfg.Delays, err)
	}
	for _, bad := range []string{"decision", "decision=soon", "unknown=1h", "decision=-1h"} {
		_, err := parse(env(map[string]string{"NEXUS_DASHBOARD_DELAYS": bad}), files(nil))
		var usage *UsageError
		if !errors.As(err, &usage) || usage.Variable != "NEXUS_DASHBOARD_DELAYS" {
			t.Errorf("%q : %v", bad, err)
		}
	}
}

func TestMercureNeedsItsSecret(t *testing.T) {
	_, err := parse(env(map[string]string{"MERCURE_URL": "https://hub.example/.well-known/mercure"}), files(nil))
	var usage *UsageError
	if !errors.As(err, &usage) || usage.Variable != "MERCURE_PUBLISHER_SECRET_FILE" {
		t.Fatalf("erreur : %v", err)
	}
	cfg, err := parse(env(map[string]string{"NEXUS_DASHBOARD_REFRESH": "30s"}), files(nil))
	if err != nil || cfg.Refresh != 30*time.Second {
		t.Fatalf("rafraîchissement %v, %v", cfg.Refresh, err)
	}
	if _, err := parse(env(map[string]string{"NEXUS_DASHBOARD_REFRESH": "0s"}), files(nil)); err == nil {
		t.Error("un rafraîchissement nul est accepté")
	}
}

func TestTheEditionIsSoloByDefaultNexusOnRequestAndAnyOtherValueIsRefused(t *testing.T) {
	for raw, want := range map[string]webui.Edition{"": webui.Solo, "solo": webui.Solo, "nexus": webui.Nexus} {
		cfg, err := parse(env(map[string]string{"NEXUS_DASHBOARD_EDITION": raw}), files(nil))
		if err != nil || cfg.Edition != want {
			t.Errorf("%q : édition %q, %v", raw, cfg.Edition, err)
		}
	}
	_, err := parse(env(map[string]string{"NEXUS_DASHBOARD_EDITION": "cloud"}), files(nil))
	var usage *UsageError
	if !errors.As(err, &usage) || usage.Variable != "NEXUS_DASHBOARD_EDITION" || !errors.Is(err, errUnknownEdition) || strings.Contains(err.Error(), "cloud") {
		t.Fatalf("erreur : %v", err)
	}
}

func TestTheHubAddressIsReadFromItsVariableAndEmptyWithoutIt(t *testing.T) {
	cfg, err := parse(env(nil), files(nil))
	if err != nil || cfg.HubURL != "" {
		t.Fatalf("sans variable : %q, %v", cfg.HubURL, err)
	}
	cfg, err = parse(env(map[string]string{"NEXUS_DASHBOARD_HUB_URL": "https://hub.example/.well-known/mercure"}), files(nil))
	if err != nil || cfg.HubURL != "https://hub.example/.well-known/mercure" {
		t.Fatalf("adresse du hub : %q, %v", cfg.HubURL, err)
	}
}

// NEXUS_DASHBOARD_CHANGE_SOURCE says where « Prêt » validates a change: repo-dir when unset, forge, nothing else.
func TestParseChangeSource(t *testing.T) {
	for _, tc := range []struct {
		raw  string
		want changeSource
	}{{"", changeSourceRepoDir}, {"repo-dir", changeSourceRepoDir}, {"forge", changeSourceForge}} {
		cfg, err := parse(env(map[string]string{"NEXUS_DASHBOARD_CHANGE_SOURCE": tc.raw}), files(nil))
		if err != nil || cfg.ChangeSource != tc.want {
			t.Errorf("%q: source %q, error %v", tc.raw, cfg.ChangeSource, err)
		}
	}

	_, err := parse(env(map[string]string{"NEXUS_DASHBOARD_CHANGE_SOURCE": "clone"}), files(nil))
	var usage *UsageError
	if !errors.As(err, &usage) || usage.Variable != "NEXUS_DASHBOARD_CHANGE_SOURCE" || !errors.Is(err, errUnknownChangeSource) {
		t.Fatalf("error: %v", err)
	}
}

// Requirement "Drafting run on a loopback host or behind the sign-in" (dashboard-ui), design D9: NEXUS_DASHBOARD_SSO is
// true or false, empty reads false, and any other value is a configuration error that keeps the value in a field.
func TestParseSSO(t *testing.T) {
	for _, tc := range []struct {
		name, raw string
		want      bool
	}{
		{"true marks the dashboard behind the sign-in", "true", true},
		{"an unset value reads false", "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg, err := parse(env(map[string]string{"NEXUS_DASHBOARD_SSO": tc.raw}), files(nil))
			if err != nil || cfg.SSO != tc.want {
				t.Errorf("%q : sso %v, %v", tc.raw, cfg.SSO, err)
			}
		})
	}
	t.Run("another value is refused and kept in the error", func(t *testing.T) {
		_, err := parse(env(map[string]string{"NEXUS_DASHBOARD_SSO": "yes"}), files(nil))
		var invalid *InvalidSSOSettingError
		if !errors.As(err, &invalid) || invalid.Value != "yes" || strings.Contains(err.Error(), "yes") {
			t.Fatalf("erreur : %v", err)
		}
	})
}

// Design D8: NEXUS_DASHBOARD_ACCEPTORS lists the acceptors of a gated project, comma-separated.
func TestParseAcceptors(t *testing.T) {
	for _, tc := range []struct {
		name, raw string
		want      []string
	}{
		{"the entries are trimmed and the empty ones dropped", " alice, bob ,", []string{"alice", "bob"}},
		{"an unset value gives no acceptor", "", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg, err := parse(env(map[string]string{"NEXUS_DASHBOARD_ACCEPTORS": tc.raw}), files(nil))
			if err != nil || !slices.Equal(cfg.Acceptors, tc.want) || (tc.want == nil && len(cfg.Acceptors) != 0) {
				t.Errorf("%q : acceptors %q, %v, want %q", tc.raw, cfg.Acceptors, err, tc.want)
			}
		})
	}
}

func TestTheDashboardDoesNotStartWithoutTheClientTokenFileAndNamesTheVariable(t *testing.T) {
	_, err := parse(env(map[string]string{"NEXUS_DASHBOARD_CLIENT_TOKEN_FILE": ""}), files(nil))

	var usage *UsageError
	if !errors.As(err, &usage) || usage.Variable != "NEXUS_DASHBOARD_CLIENT_TOKEN_FILE" {
		t.Fatalf("erreur : %v", err)
	}
}

func TestTheClientTokenIsReadFromItsFileWithoutTheTrailingNewline(t *testing.T) {
	cfg, err := parse(env(nil), files(map[string]string{"client-token": "tok\n"}))

	if err != nil || string(cfg.ClientToken) != "tok" {
		t.Fatalf("jeton client %q, %v", cfg.ClientToken, err)
	}
}

func TestTheOperatorURLIsParsedAtStartupAndKeepsItsPathAsPrefix(t *testing.T) {
	cfg, err := parse(env(map[string]string{"NEXUS_OPERATOR_URL": "https://op.example.test/prefix"}), files(nil))

	if err != nil || cfg.OperatorBase == nil || cfg.OperatorBase.Path != "/prefix" || cfg.OperatorBase.Host != "op.example.test" {
		t.Fatalf("base de l'opérateur %v, %v", cfg.OperatorBase, err)
	}
	if cfg.OperatorURL != "https://op.example.test/prefix" {
		t.Errorf("adresse de l'opérateur %q", cfg.OperatorURL)
	}
}

func TestAnOperatorURLWithoutSchemeOrMalformedNamesItsVariableAndNeverItsValue(t *testing.T) {
	for _, bad := range []string{"operator.example.test", "http://%zz"} {
		_, err := parse(env(map[string]string{"NEXUS_OPERATOR_URL": bad}), files(nil))

		var usage *UsageError
		if !errors.As(err, &usage) || usage.Variable != "NEXUS_OPERATOR_URL" || strings.Contains(err.Error(), bad) {
			t.Errorf("%q : %v", bad, err)
		}
	}
}

// Requirement "Cluster rates": both rates or neither; one without the other, or a malformed one, names its variable.
func TestParseRates(t *testing.T) {
	t.Run("both unset give no rates", func(t *testing.T) {
		cfg, err := parse(env(nil), files(nil))
		if err != nil || cfg.Rates != nil {
			t.Fatalf("tarifs %+v, %v", cfg.Rates, err)
		}
	})
	t.Run("both set are read in micros", func(t *testing.T) {
		cfg, err := parse(env(map[string]string{"NEXUS_DASHBOARD_CORE_HOUR_EUR": "0.04", "NEXUS_DASHBOARD_GIB_HOUR_EUR": "0.005"}), files(nil))
		if err != nil || cfg.Rates == nil || cfg.Rates.CoreHour != 40_000 || cfg.Rates.GiBHour != 5_000 {
			t.Fatalf("tarifs %+v, %v", cfg.Rates, err)
		}
	})
	t.Run("one rate missing names the GiB-hour setting", func(t *testing.T) {
		_, err := parse(env(map[string]string{"NEXUS_DASHBOARD_CORE_HOUR_EUR": "0.04"}), files(nil))
		var usage *UsageError
		if !errors.As(err, &usage) || usage.Variable != "NEXUS_DASHBOARD_GIB_HOUR_EUR" || !errors.Is(err, errRateMissing) {
			t.Fatalf("erreur : %v", err)
		}
	})
	for _, name := range []string{"NEXUS_DASHBOARD_CORE_HOUR_EUR", "NEXUS_DASHBOARD_GIB_HOUR_EUR"} {
		t.Run("a malformed "+name+" names its variable and never its value", func(t *testing.T) {
			extra := map[string]string{"NEXUS_DASHBOARD_CORE_HOUR_EUR": "0.04", "NEXUS_DASHBOARD_GIB_HOUR_EUR": "0.005", name: "abc"}
			_, err := parse(env(extra), files(nil))
			var usage *UsageError
			var invalid *costsdomain.InvalidAmountError
			if !errors.As(err, &usage) || usage.Variable != name || !errors.As(err, &invalid) || strings.Contains(err.Error(), "abc") {
				t.Fatalf("erreur : %v", err)
			}
		})
	}
}

func TestThePublicForgeAddressIsItsVariableElseTheForgeAddress(t *testing.T) {
	for _, c := range []struct {
		vars map[string]string
		want string
	}{
		{nil, ""},
		{map[string]string{"FORGEJO_URL": "http://forgejo.ns.svc:3000"}, "http://forgejo.ns.svc:3000"},
		{map[string]string{"FORGEJO_URL": "http://forgejo.ns.svc:3000", "NEXUS_DASHBOARD_FORGE_PUBLIC_URL": "https://f.x"}, "https://f.x"},
	} {
		cfg, err := parse(env(c.vars), files(nil))
		if err != nil || cfg.ForgePublicURL != c.want {
			t.Errorf("%v: %q, %v; want %q", c.vars, cfg.ForgePublicURL, err, c.want)
		}
	}
}
