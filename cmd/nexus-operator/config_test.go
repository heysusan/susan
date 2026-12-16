package main

import (
	"context"
	"encoding/pem"
	"errors"
	corev1 "k8s.io/api/core/v1"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	"github.com/gplanchat/susan/internal/operator/application"
	"github.com/gplanchat/susan/internal/operator/domain"
	"github.com/gplanchat/susan/internal/operator/infrastructure/kube"
)

var complete = map[string]string{
	"NEXUS_OPERATOR_COLLECTOR_IMAGE": "registry.example.test/nexus-collector:1",
	"NEXUS_OPERATOR_ENDPOINT":        "plane.nexus-system.svc:7443",
	"NEXUS_OPERATOR_GRPC_CERT":       "/run/nexus/grpc/tls.crt",
	"NEXUS_OPERATOR_GRPC_KEY":        "/run/nexus/grpc/tls.key",
	"NEXUS_OPERATOR_GRPC_CA":         "/run/nexus/grpc/ca.crt",
	"NEXUS_OPERATOR_TOKEN_KEY_FILE":  "/run/nexus/token/key",
	"NEXUS_OPERATOR_API_CERT":        "/run/nexus/api/tls.crt",
	"NEXUS_OPERATOR_API_KEY":         "/run/nexus/api/tls.key",
	"NEXUS_OPERATOR_API_TOKEN_FILE":  "/run/nexus/api/token",
}

func env(overrides map[string]string, drop ...string) func(string) string {
	values := map[string]string{}
	for k, v := range complete {
		values[k] = v
	}
	for k, v := range overrides {
		values[k] = v
	}
	for _, k := range drop {
		delete(values, k)
	}
	return func(k string) string { return values[k] }
}

// key answers every file read with the same content: the token key and the access token of the API.
func key(content string) func(string) ([]byte, error) {
	return func(string) ([]byte, error) { return []byte(content), nil }
}

var goodKey = strings.Repeat("k", 32)

func TestTheDefaultsApplyToWhatIsNotSet(t *testing.T) {
	cfg, err := parse(env(nil), key(goodKey))

	if err != nil {
		t.Fatal(err)
	}
	if cfg.Queue != "runs" || cfg.ClusterQueue != "nexus-cq" || cfg.TLSSecret != "nexus-collector-tls" || cfg.GlobalLimit != 10 || cfg.ProjectLimit != 3 ||
		cfg.Retries != 2 || cfg.GRPCAddr != ":7443" || cfg.Heartbeat != 10*time.Second || cfg.Sweep != 10*time.Second || cfg.TTL != 86400 {
		t.Errorf("got %+v", cfg)
	}
	if cfg.Namespace != "nexus-system" || cfg.ServiceAccount != "nexus-operator" || cfg.ControlPlanePort != 7443 {
		t.Errorf("got %+v", cfg)
	}
	if cfg.AgentImage != complete["NEXUS_OPERATOR_COLLECTOR_IMAGE"] || string(cfg.TokenKey) != goodKey {
		t.Errorf("got %+v", cfg)
	}
}

func TestEveryValueCanBeSet(t *testing.T) {
	cfg, err := parse(env(map[string]string{
		"NEXUS_OPERATOR_QUEUE": "q", "NEXUS_OPERATOR_CLUSTER_QUEUE": "cq", "NEXUS_OPERATOR_LIMIT_GLOBAL": "50", "NEXUS_OPERATOR_LIMIT_PER_PROJECT": "7",
		"NEXUS_OPERATOR_RETRIES": "0", "NEXUS_OPERATOR_GRPC_ADDR": ":9000", "NEXUS_OPERATOR_HEARTBEAT": "5s", "NEXUS_OPERATOR_SWEEP": "30s",
	}), key(goodKey))

	if err != nil {
		t.Fatal(err)
	}
	if cfg.Queue != "q" || cfg.ClusterQueue != "cq" || cfg.GlobalLimit != 50 || cfg.ProjectLimit != 7 || cfg.Retries != 0 ||
		cfg.GRPCAddr != ":9000" || cfg.Heartbeat != 5*time.Second || cfg.Sweep != 30*time.Second {
		t.Errorf("got %+v", cfg)
	}
}

func TestAMissingVariableIsNamedByAPropertyAndNotByTheMessage(t *testing.T) {
	for name := range complete {
		_, err := parse(env(nil, name), key(goodKey))

		var usage *UsageError
		if !errors.As(err, &usage) || usage.Variable != name || strings.Contains(err.Error(), name) {
			t.Errorf("%s: got %v", name, err)
		}
	}
}

func TestAValueThatIsNotANumberOrADurationIsRefusedWithoutItsValue(t *testing.T) {
	for name, value := range map[string]string{
		"NEXUS_OPERATOR_LIMIT_GLOBAL": "many", "NEXUS_OPERATOR_LIMIT_PER_PROJECT": "-1", "NEXUS_OPERATOR_RETRIES": "x", "NEXUS_OPERATOR_HEARTBEAT": "soon", "NEXUS_OPERATOR_SWEEP": "0s",
	} {
		_, err := parse(env(map[string]string{name: value}), key(goodKey))

		var usage *UsageError
		if !errors.As(err, &usage) || usage.Variable != name || errors.Unwrap(err) == nil || strings.Contains(err.Error(), value) {
			t.Errorf("%s=%s: got %v", name, value, err)
		}
	}
}

func TestATokenKeyThatCannotBeReadOrIsTooShortIsRefusedWithItsCause(t *testing.T) {
	_, readErr := parse(env(nil), func(string) ([]byte, error) { return nil, os.ErrNotExist })
	_, shortErr := parse(env(nil), key("short"))

	var usage *UsageError
	if !errors.As(readErr, &usage) || usage.Variable != "NEXUS_OPERATOR_TOKEN_KEY_FILE" || !errors.Is(readErr, os.ErrNotExist) {
		t.Errorf("got %v", readErr)
	}
	var tooShort *application.InvalidTokenKeyError
	if !errors.As(shortErr, &usage) || !errors.As(shortErr, &tooShort) || strings.Contains(shortErr.Error(), "short") {
		t.Errorf("got %v", shortErr)
	}
}

func TestATrailingNewlineOfTheKeyFileIsNotPartOfTheKey(t *testing.T) {
	cfg, err := parse(env(nil), key(goodKey+"\n"))

	if err != nil || string(cfg.TokenKey) != goodKey {
		t.Errorf("got %q, %v", cfg.TokenKey, err)
	}
}

func TestTheControlPlanePortComesFromTheListenAddress(t *testing.T) {
	cfg, err := parse(env(map[string]string{"NEXUS_OPERATOR_GRPC_ADDR": "0.0.0.0:9000", "NEXUS_OPERATOR_NAMESPACE": "ops", "NEXUS_OPERATOR_SERVICE_ACCOUNT": "operator"}), key(goodKey))

	if err != nil || cfg.ControlPlanePort != 9000 || cfg.Namespace != "ops" || cfg.ServiceAccount != "operator" {
		t.Errorf("got %+v, %v", cfg, err)
	}
}

func TestAListenAddressWithoutAPortIsRefusedWithoutItsValue(t *testing.T) {
	for _, addr := range []string{"nowhere", ":port", ":0", ":70000"} {
		_, err := parse(env(map[string]string{"NEXUS_OPERATOR_GRPC_ADDR": addr}), key(goodKey))

		var usage *UsageError
		if !errors.As(err, &usage) || usage.Variable != "NEXUS_OPERATOR_GRPC_ADDR" || strings.Contains(err.Error(), addr) {
			t.Errorf("%s: got %v", addr, err)
		}
	}
}

func TestTheAPIListensOnItsOwnPortWithTheTokenOfItsFile(t *testing.T) {
	cfg, err := parse(env(nil), key(goodKey+"\n"))

	if err != nil || cfg.APIAddr != ":8443" || string(cfg.APIToken) != goodKey || cfg.APICert != "/run/nexus/api/tls.crt" || cfg.APIKey != "/run/nexus/api/tls.key" {
		t.Errorf("got %+v, %v", cfg, err)
	}
	other, _ := parse(env(map[string]string{"NEXUS_OPERATOR_API_ADDR": "127.0.0.1:9443"}), key(goodKey))
	if other.APIAddr != "127.0.0.1:9443" {
		t.Errorf("got %q", other.APIAddr)
	}
}

func TestAnEmptyAccessTokenIsRefusedBecauseItWouldLetEveryoneIn(t *testing.T) {
	read := func(path string) ([]byte, error) {
		if path == complete["NEXUS_OPERATOR_API_TOKEN_FILE"] {
			return []byte("\n"), nil
		}
		return []byte(goodKey), nil
	}

	_, err := parse(env(nil), read)

	var usage *UsageError
	if !errors.As(err, &usage) || usage.Variable != "NEXUS_OPERATOR_API_TOKEN_FILE" {
		t.Errorf("got %v", err)
	}
}

func TestTheLimitsOfSomeProjectsCanDifferFromTheDefault(t *testing.T) {
	cfg, err := parse(env(map[string]string{"NEXUS_OPERATOR_LIMITS_PER_PROJECT": "alpha=1, beta=5"}), key(goodKey))

	if err != nil || len(cfg.ProjectLimits) != 2 || cfg.ProjectLimits["alpha"] != 1 || cfg.ProjectLimits["beta"] != 5 {
		t.Errorf("got %+v, %v", cfg.ProjectLimits, err)
	}
	none, _ := parse(env(nil), key(goodKey))
	if len(none.ProjectLimits) != 0 {
		t.Errorf("got %v", none.ProjectLimits)
	}
}

func TestAMalformedProjectLimitIsRefusedWithoutItsValue(t *testing.T) {
	for _, raw := range []string{"alpha", "alpha=", "=3", "alpha=x", "alpha=-1", "alpha=1,alpha=2"} {
		_, err := parse(env(map[string]string{"NEXUS_OPERATOR_LIMITS_PER_PROJECT": raw}), key(goodKey))

		var usage *UsageError
		if !errors.As(err, &usage) || usage.Variable != "NEXUS_OPERATOR_LIMITS_PER_PROJECT" || strings.Contains(err.Error(), raw) {
			t.Errorf("%q: got %v", raw, err)
		}
	}
}

func TestTheAgentPodAsksForTheResourcesTheClusterQueueCounts(t *testing.T) {
	defaults, err := parse(env(nil), key(goodKey))
	custom, _ := parse(env(map[string]string{"NEXUS_OPERATOR_COLLECTOR_CPU": "2", "NEXUS_OPERATOR_COLLECTOR_MEMORY": "4Gi"}), key(goodKey))

	if err != nil || defaults.AgentCPU.String() != "500m" || defaults.AgentMemory.String() != "1Gi" || custom.AgentCPU.String() != "2" || custom.AgentMemory.String() != "4Gi" {
		t.Errorf("got %v %v, %v %v, %v", defaults.AgentCPU.String(), defaults.AgentMemory.String(), custom.AgentCPU.String(), custom.AgentMemory.String(), err)
	}
}

func TestAResourceQuantityThatIsNotOneIsRefusedWithoutItsValue(t *testing.T) {
	for _, name := range []string{"NEXUS_OPERATOR_COLLECTOR_CPU", "NEXUS_OPERATOR_COLLECTOR_MEMORY"} {
		_, err := parse(env(map[string]string{name: "lots"}), key(goodKey))

		var usage *UsageError
		if !errors.As(err, &usage) || usage.Variable != name || strings.Contains(err.Error(), "lots") || errors.Unwrap(err) == nil {
			t.Errorf("%s: got %v", name, err)
		}
	}
}

// provision runs with the rights of an administrator, from a workstation: it needs none of the secrets of the controller.
func TestProvisioningNeedsNoSecretOfTheController(t *testing.T) {
	got, err := parseProvision(func(k string) string {
		return map[string]string{"NEXUS_OPERATOR_NAMESPACE": "ops", "NEXUS_OPERATOR_GRPC_ADDR": ":9000"}[k]
	})

	if err != nil || got.Namespace != "ops" || got.ControlPlanePort != 9000 || got.Queue != "runs" || got.ClusterQueue != "nexus-cq" || got.ServiceAccount != "nexus-operator" {
		t.Errorf("got %+v, %v", got, err)
	}
}

func TestProvisioningRefusesAListenAddressWithoutAPort(t *testing.T) {
	_, err := parseProvision(func(k string) string { return map[string]string{"NEXUS_OPERATOR_GRPC_ADDR": "nowhere"}[k] })

	var usage *UsageError
	if !errors.As(err, &usage) || usage.Variable != "NEXUS_OPERATOR_GRPC_ADDR" {
		t.Errorf("got %v", err)
	}
}

// A NEXUS_OPERATOR_DASHBOARD_PORT left in the environment is ignored: the operator starts and the pods of the runs
// reach the operator only.
func TestALeftoverDashboardPortOpensNoPortOfTheDashboard(t *testing.T) {
	settings, err := parseProvision(func(k string) string {
		return map[string]string{"NEXUS_OPERATOR_DASHBOARD_PORT": "8090"}[k]
	})
	if err != nil {
		t.Fatalf("leftover dashboard port: %v", err)
	}

	want := kube.ControlPlaneRef{Namespace: "nexus-system", Port: 7443}
	if got := provisionConfig(settings, "").ControlPlane; got != want {
		t.Errorf("control plane: got %+v, want %+v", got, want)
	}
}

// The clone and the push of a run reach Forgejo, by default the one the chart installs in nexus-forge.
func TestThePoliciesOpenTheForgeOfTheChartUnlessAnotherIsGiven(t *testing.T) {
	get := func(m map[string]string) func(string) string { return func(k string) string { return m[k] } }

	def, err := parseProvision(get(nil))
	if err != nil || def.ForgeNamespace != "nexus-forge" || def.ForgePort != 3000 {
		t.Fatalf("default: %s:%d, %v", def.ForgeNamespace, def.ForgePort, err)
	}
	other, err := parseProvision(get(map[string]string{"NEXUS_OPERATOR_FORGE_NAMESPACE": "git", "NEXUS_OPERATOR_FORGE_PORT": "8080"}))
	if err != nil || other.ForgeNamespace != "git" || other.ForgePort != 8080 {
		t.Fatalf("given: %s:%d, %v", other.ForgeNamespace, other.ForgePort, err)
	}
	var usage *UsageError
	if _, err := parseProvision(get(map[string]string{"NEXUS_OPERATOR_FORGE_PORT": "http"})); !errors.As(err, &usage) || usage.Variable != "NEXUS_OPERATOR_FORGE_PORT" {
		t.Errorf("an invalid port: %v", err)
	}
}

// runtime.image is checked in the registry of the cluster only when the operator knows how to reach it.
func TestTheRegistryIsCheckedOnlyWithItsNameAndItsAddress(t *testing.T) {
	none, err := parse(env(nil), key(goodKey))
	if err != nil || none.Registry != "" || none.RegistryURL != "" {
		t.Fatalf("default: %+v, %v", none, err)
	}
	both, err := parse(env(map[string]string{"NEXUS_OPERATOR_REGISTRY": "localhost:32000", "NEXUS_OPERATOR_REGISTRY_URL": "http://registry.container-registry.svc:5000"}), key(goodKey))
	if err != nil || both.Registry != "localhost:32000" || both.RegistryURL != "http://registry.container-registry.svc:5000" {
		t.Fatalf("both: %+v, %v", both, err)
	}
	var usage *UsageError
	if _, err := parse(env(map[string]string{"NEXUS_OPERATOR_REGISTRY": "localhost:32000"}), key(goodKey)); !errors.As(err, &usage) || usage.Variable != "NEXUS_OPERATOR_REGISTRY_URL" {
		t.Errorf("a name without its address: %v", err)
	}
	if _, err := parse(env(map[string]string{"NEXUS_OPERATOR_REGISTRY_URL": "http://r:5000"}), key(goodKey)); !errors.As(err, &usage) || usage.Variable != "NEXUS_OPERATOR_REGISTRY" {
		t.Errorf("an address without its name: %v", err)
	}
}

// Scenario « Jeton absent »: without an admin token, the preparation of projects is off and the operator still starts.
func TestThePreparationOfProjectsIsOffWithoutItsSettings(t *testing.T) {
	cfg, err := parse(env(nil), key("0123456789abcdef0123456789abcdef"))
	if err != nil || cfg.Admin.Enabled() {
		t.Fatalf("parse = %+v, %v; want the preparation off and no error", cfg.Admin, err)
	}
}

func TestThePreparationOfProjectsNeedsTheForgeAndBothTokens(t *testing.T) {
	admin := map[string]string{
		"NEXUS_OPERATOR_ADMIN_TOKEN_FILE": "/run/nexus/admin/token", "NEXUS_OPERATOR_FORGE_URL": "http://forgejo.nexus-forge.svc:3000",
		"NEXUS_OPERATOR_FORGE_ADMIN_TOKEN_FILE": "/run/nexus/forge/token", "NEXUS_OPERATOR_FORGE_OWNER": "gplanchat",
		"NEXUS_OPERATOR_RUNNER_IMAGE": "localhost:32000/nexus/nexus-runner-flow:1",
	}
	cfg, err := parse(env(admin), key("0123456789abcdef0123456789abcdef"))
	if err != nil || !cfg.Admin.Enabled() || cfg.Admin.ForgeOwner != "gplanchat" || cfg.Admin.Issuer != "nexus-ca" || cfg.Admin.RunnerImage != "localhost:32000/nexus/nexus-runner-flow:1" {
		t.Fatalf("parse = %+v, %v; want the preparation on, owner gplanchat, issuer nexus-ca", cfg.Admin, err)
	}
	for _, missing := range []string{"NEXUS_OPERATOR_FORGE_URL", "NEXUS_OPERATOR_FORGE_ADMIN_TOKEN_FILE", "NEXUS_OPERATOR_FORGE_OWNER"} {
		partial := map[string]string{}
		for k, v := range admin {
			if k != missing {
				partial[k] = v
			}
		}
		_, err := parse(env(partial), key("0123456789abcdef0123456789abcdef"))
		var usage *UsageError
		if !errors.As(err, &usage) || usage.Variable != missing {
			t.Errorf("without %s: err = %v, want a UsageError naming it", missing, err)
		}
	}
}

// Before the bootstrap Job issues the admin token of the forge, its Secret is empty: the operator starts, preparation off.
func TestAnEmptyAdminTokenOfTheForgeLeavesThePreparationOff(t *testing.T) {
	files := func(name string) ([]byte, error) {
		if name == "/run/nexus/forge/token" {
			return []byte("\n"), nil
		}
		return []byte("0123456789abcdef0123456789abcdef"), nil
	}
	cfg, err := parse(env(map[string]string{
		"NEXUS_OPERATOR_ADMIN_TOKEN_FILE": "/run/nexus/admin/token", "NEXUS_OPERATOR_FORGE_URL": "http://forgejo.nexus-forge.svc:3000",
		"NEXUS_OPERATOR_FORGE_ADMIN_TOKEN_FILE": "/run/nexus/forge/token", "NEXUS_OPERATOR_FORGE_OWNER": "gplanchat",
	}), files)
	if err != nil || cfg.Admin.Enabled() {
		t.Fatalf("parse = %+v, %v; want no error and the preparation off", cfg.Admin.Enabled(), err)
	}
}

// The client of the manager reads the Secrets from the API server: a cache would watch every Secret of the cluster, a right
// the operator does not hold (it reads the Secrets of a project through the ClusterRole bound in that project only).
func TestTheManagerDoesNotCacheSecrets(t *testing.T) {
	opts := managerOptions()
	if opts.Client.Cache == nil {
		t.Fatal("no cache options for the client of the manager")
	}
	uncached := map[string]bool{}
	for _, o := range opts.Client.Cache.DisableFor {
		switch o.(type) {
		case *corev1.Secret:
			uncached["Secret"] = true
		case *corev1.ConfigMap: // list only, no watch: the token reports of the runs
			uncached["ConfigMap"] = true
		}
	}
	if !uncached["Secret"] || !uncached["ConfigMap"] {
		t.Errorf("uncached kinds = %v, want Secret and ConfigMap", uncached)
	}
}

func TestRatesOfTheOperator(t *testing.T) {
	t.Run("both unset give no rates", func(t *testing.T) {
		cfg, err := parse(env(nil), key(goodKey))
		if err != nil || cfg.Rates != nil {
			t.Fatalf("Rates = %v, err = %v; want nil, nil", cfg.Rates, err)
		}
	})
	t.Run("euros per hour are read in micros", func(t *testing.T) {
		cfg, err := parse(env(map[string]string{"NEXUS_OPERATOR_CORE_HOUR_EUR": "0.04", "NEXUS_OPERATOR_GIB_HOUR_EUR": "0.005"}), key(goodKey))
		if err != nil || cfg.Rates == nil || cfg.Rates.CoreHour != 40_000 || cfg.Rates.GiBHour != 5_000 {
			t.Fatalf("Rates = %v, err = %v; want 40000 and 5000", cfg.Rates, err)
		}
	})
	for _, c := range []struct{ set, missing string }{
		{"NEXUS_OPERATOR_CORE_HOUR_EUR", "NEXUS_OPERATOR_GIB_HOUR_EUR"},
		{"NEXUS_OPERATOR_GIB_HOUR_EUR", "NEXUS_OPERATOR_CORE_HOUR_EUR"},
	} {
		t.Run("only "+c.set+" names the other", func(t *testing.T) {
			_, err := parse(env(map[string]string{c.set: "0.04"}), key(goodKey))
			var usage *UsageError
			if !errors.As(err, &usage) || usage.Variable != c.missing {
				t.Fatalf("err = %v, want a UsageError naming %s", err, c.missing)
			}
		})
	}
	for _, name := range []string{"NEXUS_OPERATOR_CORE_HOUR_EUR", "NEXUS_OPERATOR_GIB_HOUR_EUR"} {
		t.Run("a malformed "+name+" is named without its value", func(t *testing.T) {
			_, err := parse(env(map[string]string{"NEXUS_OPERATOR_CORE_HOUR_EUR": "0.04", "NEXUS_OPERATOR_GIB_HOUR_EUR": "0.005", name: "abc"}), key(goodKey))
			var usage *UsageError
			if !errors.As(err, &usage) || usage.Variable != name || errors.Unwrap(err) == nil || strings.Contains(err.Error(), "abc") {
				t.Fatalf("err = %v, want a UsageError naming %s with its cause", err, name)
			}
		})
	}
}

// Scenario « Forge merge by the operator »: the forge of the merge requests is read on the docker engine without the admin
// token of the preparation; an empty URL leaves the forge adapter out.
func TestForgeSettings(t *testing.T) {
	t.Run("the docker engine reads the forge URL without the admin token", func(t *testing.T) {
		cfg, err := parseDocker(only(dockerSettings(t.TempDir(), map[string]string{"NEXUS_OPERATOR_FORGE_URL": "http://forgejo:3000"})), files)
		if err != nil || cfg.Forge.URL != "http://forgejo:3000" {
			t.Fatalf("parseDocker = %+v, %v; want the URL http://forgejo:3000", cfg.Forge, err)
		}
		merger, err := forgeAdapter(cfg.Forge, files)
		if err != nil || merger == nil || merger.BaseURL != "http://forgejo:3000" {
			t.Fatalf("forgeAdapter = %+v, %v; want a merger on http://forgejo:3000", merger, err)
		}
	})
	t.Run("an empty URL gives no forge adapter", func(t *testing.T) {
		cfg, err := parseDocker(only(dockerSettings(t.TempDir(), nil)), files)
		if err != nil || cfg.Forge.URL != "" {
			t.Fatalf("parseDocker = %+v, %v; want no URL", cfg.Forge, err)
		}
		if merger, err := forgeAdapter(cfg.Forge, files); err != nil || merger != nil {
			t.Fatalf("forgeAdapter = %+v, %v; want no merger and no error", merger, err)
		}
	})
}

// Scenario « Forge merge by the operator »: the client of the merge requests trusts the authority named by
// NEXUS_OPERATOR_FORGE_CA_FILE and gives up after 10 s; a CA file that cannot be read or holds no certificate stops the start.
func TestForgeAdapterTrustsTheForgeCA(t *testing.T) {
	t.Run("the client reaches a forge signed by the CA and times out after 10 s", func(t *testing.T) {
		srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) }))
		defer srv.Close()
		caFile := filepath.Join(t.TempDir(), "ca.crt")
		ca := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: srv.Certificate().Raw})
		if err := os.WriteFile(caFile, ca, 0o600); err != nil {
			t.Fatal(err)
		}
		merger, err := forgeAdapter(ForgeSettings{URL: srv.URL, CAFile: caFile}, os.ReadFile)
		if err != nil || merger == nil || merger.Client == nil {
			t.Fatalf("forgeAdapter = %+v, %v; want a merger with a client", merger, err)
		}
		if merger.Client.Timeout != 10*time.Second {
			t.Errorf("Timeout = %v, want 10s", merger.Client.Timeout)
		}
		resp, err := merger.Client.Get(srv.URL)
		if err != nil {
			t.Fatalf("GET on the forge signed by the CA: %v", err)
		}
		_ = resp.Body.Close()
	})
	for name, readFile := range map[string]func(string) ([]byte, error){
		"an unreadable CA file":               func(string) ([]byte, error) { return nil, os.ErrPermission },
		"a CA file that holds no certificate": func(string) ([]byte, error) { return []byte("not a certificate\n"), nil },
	} {
		t.Run(name+" names NEXUS_OPERATOR_FORGE_CA_FILE", func(t *testing.T) {
			_, err := forgeAdapter(ForgeSettings{URL: "https://forgejo.example.test", CAFile: "/run/nexus/forge/ca.crt"}, readFile)
			var usage *UsageError
			if !errors.As(err, &usage) || usage.Variable != "NEXUS_OPERATOR_FORGE_CA_FILE" {
				t.Fatalf("forgeAdapter error = %v, want a *UsageError on NEXUS_OPERATOR_FORGE_CA_FILE", err)
			}
		})
	}
}

// Spec project-budget, « Stop at the first cap reached », « Cluster cost between two passes »: the sweep interval of
// the Kubernetes engine is at most one minute.
func TestKubernetesSweepAboveAMinuteFails(t *testing.T) {
	var usage *UsageError
	_, err := parse(env(map[string]string{"NEXUS_OPERATOR_SWEEP": "2m"}), key(goodKey))
	if !errors.As(err, &usage) || usage.Variable != "NEXUS_OPERATOR_SWEEP" {
		t.Errorf("NEXUS_OPERATOR_SWEEP=2m : %v, want a UsageError naming NEXUS_OPERATOR_SWEEP", err)
	}
	cfg, err := parse(env(map[string]string{"NEXUS_OPERATOR_SWEEP": "60s"}), key(goodKey))
	if err != nil || cfg.Sweep != time.Minute {
		t.Errorf("NEXUS_OPERATOR_SWEEP=60s : %v, %v, want one minute accepted", cfg.Sweep, err)
	}
}

// Scenario « Forge merge by the operator »: both engines wire the merge routes when NEXUS_OPERATOR_FORGE_URL is set, and
// leave them out when it is empty, so that the routes answer forge_unavailable.
func TestTheMergeRoutesAreWiredOnlyWithAForgeURL(t *testing.T) {
	log := slog.New(slog.DiscardHandler)
	preparer := func() (*application.Preparer, error) { return &application.Preparer{}, nil }
	for _, c := range []struct {
		name, url string
		wired     bool
	}{{"with a forge URL", "http://forgejo:3000", true}, {"without a forge URL", "", false}} {
		t.Run("kubernetes engine "+c.name, func(t *testing.T) {
			opts, err := apiOptions(Config{Forge: ForgeSettings{URL: c.url}}, fake.NewClientBuilder().Build(), &kube.ClusterModelCredential{}, preparer, log)
			if err != nil {
				t.Fatalf("apiOptions: %v", err)
			}
			if (opts.Merges != nil) != c.wired {
				t.Errorf("Merges = %v, want wired %v", opts.Merges, c.wired)
			}
		})
		t.Run("docker engine "+c.name, func(t *testing.T) {
			cfg, err := parseDocker(only(dockerSettings(t.TempDir(), map[string]string{"NEXUS_OPERATOR_FORGE_URL": c.url})), files)
			if err != nil {
				t.Fatal(err)
			}
			opts, err := dockerAPIOptions(cfg, log)
			if err != nil {
				t.Fatalf("dockerAPIOptions: %v", err)
			}
			if (opts.Merges != nil) != c.wired {
				t.Errorf("Merges = %v, want wired %v", opts.Merges, c.wired)
			}
		})
	}
}

// Scenario « Gate token missing »: the token of nexus-gate is read from its file at each call, without its trailing new
// line; a missing or empty file gives a GateTokenMissingError naming the file, and no variable gives no token func.
func TestGateTokenFile(t *testing.T) {
	t.Run("a file gives its content without new line, read again after a rewrite", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "nexus-gate-token")
		if err := os.WriteFile(path, []byte("first-token\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		token := gateToken(path, os.ReadFile)
		if token == nil {
			t.Fatal("gateToken = nil, want a func for a set path")
		}
		if got, err := token(context.Background()); err != nil || got != "first-token" {
			t.Fatalf("token = %q, %v; want first-token", got, err)
		}
		if err := os.WriteFile(path, []byte("second-token\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if got, err := token(context.Background()); err != nil || got != "second-token" {
			t.Fatalf("token after the rewrite = %q, %v; want second-token", got, err)
		}
	})
	t.Run("a missing file gives GateTokenMissingError with its path and the error it wraps", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "absent")
		token := gateToken(path, os.ReadFile)
		if token == nil {
			t.Fatal("gateToken = nil, want a func for a set path")
		}
		_, err := token(context.Background())
		var missing *application.GateTokenMissingError
		if !errors.As(err, &missing) || missing.Path != path {
			t.Fatalf("token error = %v, want a *GateTokenMissingError on %s", err, path)
		}
		if !errors.Is(err, os.ErrNotExist) {
			t.Errorf("token error = %v, want it to wrap os.ErrNotExist", err)
		}
	})
	t.Run("an empty file gives GateTokenMissingError with no cause", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "nexus-gate-token")
		if err := os.WriteFile(path, []byte("\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		token := gateToken(path, os.ReadFile)
		if token == nil {
			t.Fatal("gateToken = nil, want a func for a set path")
		}
		_, err := token(context.Background())
		var missing *application.GateTokenMissingError
		if !errors.As(err, &missing) || missing.Path != path || missing.Err != nil {
			t.Fatalf("token error = %v, want a *GateTokenMissingError on %s with a nil Err", err, path)
		}
	})
	t.Run("an empty variable gives no token func", func(t *testing.T) {
		if token := gateToken("", os.ReadFile); token != nil {
			t.Error("gateToken(\"\") is not nil, want nil")
		}
	})
}

// Scenario « Gate token missing » and requirement « Branch protection of a gated project »: NEXUS_OPERATOR_GATE_PROJECTS is
// read on both engines, entries trimmed and empty ones dropped.
func TestGateProjects(t *testing.T) {
	want := []domain.ProjectID{"susan", "gladia"}
	for _, c := range []struct {
		name, raw string
		want      []domain.ProjectID
	}{{"a list with blanks and a trailing comma", " susan , gladia ,", want}, {"an empty value", "", nil}} {
		t.Run("kubernetes engine, "+c.name, func(t *testing.T) {
			cfg, err := parse(env(map[string]string{"NEXUS_OPERATOR_GATE_PROJECTS": c.raw}), key(goodKey))
			if err != nil {
				t.Fatalf("parse: %v", err)
			}
			if !slices.Equal(cfg.Gate.Projects, c.want) {
				t.Errorf("Gate.Projects = %q, want %q", cfg.Gate.Projects, c.want)
			}
		})
		t.Run("docker engine, "+c.name, func(t *testing.T) {
			cfg, err := parseDocker(only(dockerSettings(t.TempDir(), map[string]string{"NEXUS_OPERATOR_GATE_PROJECTS": c.raw})), files)
			if err != nil {
				t.Fatalf("parseDocker: %v", err)
			}
			if !slices.Equal(cfg.Gate.Projects, c.want) {
				t.Errorf("Gate.Projects = %q, want %q", cfg.Gate.Projects, c.want)
			}
		})
	}
}
