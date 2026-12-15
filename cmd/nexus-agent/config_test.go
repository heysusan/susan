package main

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gplanchat/susan/internal/agent/infrastructure/awfexec"
)

func env(values map[string]string) func(string) string {
	return func(k string) string { return values[k] }
}

// withCollector est la configuration du pod : la socket de nexus-collector, aucun secret du plan de contrôle.
var withCollector = map[string]string{
	"NEXUS_AGENT_RUN_ID": "r1", "NEXUS_AGENT_WORKFLOW": "factory/apply-change", "NEXUS_AGENT_SOCKET": "/run/nexus/collector.sock",
}

// withOperator est la configuration sans collecteur : l'opérateur, le jeton du run et l'identité TLS.
var withOperator = map[string]string{
	"NEXUS_AGENT_RUN_ID": "r1", "NEXUS_AGENT_WORKFLOW": "factory/apply-change", "NEXUS_AGENT_ENDPOINT": "operator:8443",
	"NEXUS_AGENT_TOKEN": "jeton-secret", "NEXUS_AGENT_TLS_CERT": "/tls/tls.crt", "NEXUS_AGENT_TLS_KEY": "/tls/tls.key", "NEXUS_AGENT_TLS_CA": "/tls/ca.crt",
}

func with(base, extra map[string]string) map[string]string {
	out := map[string]string{}
	for k, v := range base {
		out[k] = v
	}
	for k, v := range extra {
		out[k] = v
	}
	return out
}

// Spec run-agent, « Configuration avec collecteur » : la socket suffit, sans jeton ni certificat.
func TestTheCollectorConfigurationNeedsTheSocketAndNoSecret(t *testing.T) {
	s, err := parse(nil, env(withCollector))
	if err != nil || s.Socket != "/run/nexus/collector.sock" || s.Endpoint != "" || s.Token != "" || s.RunID != "r1" || s.Workflow != "factory/apply-change" || s.PluginMarker != "" {
		t.Fatalf("réglages : %+v (%v)", s, err)
	}
}

// Spec run-agent, « Configuration sans collecteur » : l'adresse de l'opérateur vient avec le jeton et l'identité TLS.
func TestTheOperatorConfigurationNeedsTheTokenAndTheIdentity(t *testing.T) {
	s, err := parse(nil, env(withOperator))
	if err != nil || s.Endpoint != "operator:8443" || s.Token != "jeton-secret" || s.CertFile != "/tls/tls.crt" || s.Socket != "" {
		t.Fatalf("réglages : %+v (%v)", s, err)
	}
}

func TestAMissingVariableIsNamedByAPropertyNotByTheMessage(t *testing.T) {
	for base, names := range map[*map[string]string][]string{
		&withCollector: {"NEXUS_AGENT_RUN_ID", "NEXUS_AGENT_WORKFLOW", "NEXUS_AGENT_SOCKET"},
		&withOperator:  {"NEXUS_AGENT_RUN_ID", "NEXUS_AGENT_WORKFLOW", "NEXUS_AGENT_TOKEN", "NEXUS_AGENT_TLS_CERT", "NEXUS_AGENT_TLS_KEY", "NEXUS_AGENT_TLS_CA"},
	} {
		for _, name := range names {
			values := with(*base, nil)
			delete(values, name)
			_, err := parse(nil, env(values))
			var usage *UsageError
			if !errors.As(err, &usage) || usage.Variable != name {
				t.Errorf("%s absente : %v", name, err)
				continue
			}
			if strings.Contains(err.Error(), name) || strings.Contains(err.Error(), "jeton-secret") {
				t.Errorf("le message cite la variable ou une valeur : %q", err.Error())
			}
		}
	}
}

// Un seul destinataire : la socket et l'adresse de l'opérateur ensemble sont refusées, leur absence aussi.
func TestExactlyOneRecipientIsSet(t *testing.T) {
	var usage *UsageError
	if _, err := parse(nil, env(with(withOperator, map[string]string{"NEXUS_AGENT_SOCKET": "/run/nexus/collector.sock"}))); !errors.As(err, &usage) || usage.Variable != "NEXUS_AGENT_ENDPOINT" {
		t.Errorf("deux destinataires : %v", err)
	}
	none := with(withCollector, nil)
	delete(none, "NEXUS_AGENT_SOCKET")
	if _, err := parse(nil, env(none)); !errors.As(err, &usage) || usage.Variable != "NEXUS_AGENT_SOCKET" {
		t.Errorf("aucun destinataire : %v", err)
	}
}

func TestInputsKeepTheirOrder(t *testing.T) {
	s, err := parse([]string{"--input", "change=alpha", "--input", "max_tasks=2"}, env(withCollector))
	if err != nil || len(s.Inputs) != 2 || s.Inputs[0].Name != "change" || s.Inputs[0].Value != "alpha" || s.Inputs[1].Name != "max_tasks" {
		t.Fatalf("entrées : %+v (%v)", s.Inputs, err)
	}
}

func TestAnInputWithoutAnEqualsSignIsRefusedWithoutEchoingIt(t *testing.T) {
	for _, args := range [][]string{{"--input", "secret-sans-egal"}, {"--input"}, {"--autre", "x=y"}, {"--input", "=valeur"}} {
		_, err := parse(args, env(withCollector))
		var usage *UsageError
		if !errors.As(err, &usage) || strings.Contains(err.Error(), "secret-sans-egal") {
			t.Errorf("%v : %v", args, err)
		}
	}
}

func withInputsDir(t *testing.T, files map[string]string) map[string]string {
	t.Helper()
	dir := t.TempDir()
	for name, content := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return with(withCollector, map[string]string{"NEXUS_AGENT_INPUTS_DIR": dir})
}

func TestInputsComeFromTheFilesOfTheMountedSecretWithTheirExactContent(t *testing.T) {
	s, err := parse([]string{"--input", "branch=main"}, env(withInputsDir(t, map[string]string{"change": "add-login", "prompt": "ligne 1\nligne 2\n", "..data": "x", "..2026_10_19": "y"})))
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, in := range s.Inputs {
		got[in.Name] = in.Value
	}
	if len(got) != 3 || got["change"] != "add-login" || got["prompt"] != "ligne 1\nligne 2\n" || got["branch"] != "main" {
		t.Errorf("entrées : %+v", s.Inputs)
	}
}

// Spec run-agent, « Waiver registry of the clone »: no input whose name starts with `nexus.` reaches awf, from the
// inputs directory or from the --input options, and `nexus.waivers` goes to Settings.Waivers.
func TestReservedInputsAreNotPassedToAwf(t *testing.T) {
	const registry = "- {change: add-login, gate: scope, reason: \"r\", author: \"a\", granted: 2026-12-01, expires: 2026-12-31}\n"
	cases := map[string]struct {
		args   []string
		values map[string]string
	}{
		"inputs directory": {nil, withInputsDir(t, map[string]string{"change": "add-login", "nexus.waivers": registry})},
		"input option":     {[]string{"--input", "nexus.waivers=" + registry}, withInputsDir(t, map[string]string{"change": "add-login"})},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			s, err := parse(c.args, env(c.values))
			if err != nil {
				t.Fatal(err)
			}
			if len(s.Inputs) != 1 || s.Inputs[0].Name != "change" || s.Inputs[0].Value != "add-login" {
				t.Errorf("awf inputs: %+v", s.Inputs)
			}
			if s.Waivers != registry {
				t.Errorf("waivers: %q", s.Waivers)
			}
		})
	}
	t.Run("every nexus. input is split out", func(t *testing.T) {
		awf, waivers := splitReserved([]awfexec.Input{{Name: "change", Value: "c"}, {Name: "nexus.other", Value: "x"}, {Name: "nexus.waivers", Value: "w"}})
		if len(awf) != 1 || awf[0].Name != "change" || waivers != "w" {
			t.Errorf("awf: %+v, waivers: %q", awf, waivers)
		}
	})
}

func TestAnInputsDirectoryThatCannotBeReadIsAUsageErrorWithoutItsPath(t *testing.T) {
	absent := filepath.Join(t.TempDir(), "absent")
	_, err := parse(nil, env(with(withCollector, map[string]string{"NEXUS_AGENT_INPUTS_DIR": absent})))
	var usage *UsageError
	if !errors.As(err, &usage) || usage.Variable != "NEXUS_AGENT_INPUTS_DIR" || errors.Unwrap(err) == nil || strings.Contains(err.Error(), absent) {
		t.Errorf("attendu un UsageError sur NEXUS_AGENT_INPUTS_DIR avec sa cause, reçu %v", err)
	}
}

func TestTheStatesDirectoryDefaultsToTheAwfStorage(t *testing.T) {
	for want, extra := range map[string]map[string]string{
		"/xdg/awf/states":                   {"XDG_DATA_HOME": "/xdg"},
		"/run-home/.local/share/awf/states": {"HOME": "/run-home"},
		"/state/awf":                        {"NEXUS_AGENT_STATES_DIR": "/state/awf", "XDG_DATA_HOME": "/xdg"},
	} {
		s, err := parse(nil, env(with(withCollector, extra)))
		if err != nil || s.StatesDir != want {
			t.Errorf("dossier d'état : %q (%v), attendu %q", s.StatesDir, err, want)
		}
	}
}

func TestTheHeartbeatIntervalDefaultsToTenSecondsAndCanBeSet(t *testing.T) {
	byDefault, err := parse(nil, env(withCollector))
	if err != nil || byDefault.Heartbeat != 10*time.Second {
		t.Fatalf("battement par défaut : %v (%v)", byDefault.Heartbeat, err)
	}
	set, err := parse(nil, env(with(withCollector, map[string]string{"NEXUS_AGENT_HEARTBEAT": "3s"})))
	if err != nil || set.Heartbeat != 3*time.Second {
		t.Fatalf("battement réglé : %v (%v)", set.Heartbeat, err)
	}
	for _, raw := range []string{"vite", "0s", "-5s"} {
		_, err := parse(nil, env(with(withCollector, map[string]string{"NEXUS_AGENT_HEARTBEAT": raw})))
		var usage *UsageError
		if !errors.As(err, &usage) || usage.Variable != "NEXUS_AGENT_HEARTBEAT" || strings.Contains(err.Error(), raw) {
			t.Errorf("battement %q : %v", raw, err)
		}
	}
}

func TestThePluginMarkerIsOptional(t *testing.T) {
	s, err := parse(nil, env(with(withCollector, map[string]string{"NEXUS_AGENT_PLUGIN_MARKER": "/state/tmp/plugin.ready"})))
	if err != nil || s.PluginMarker != "/state/tmp/plugin.ready" {
		t.Fatalf("témoin du plugin : %q (%v)", s.PluginMarker, err)
	}
}

// Une reprise ne nomme pas de workflow ; l'état de suspension est « waiting » par défaut.
func TestAResumeNeedsNoWorkflowAndTheSuspensionStepDefaultsToWaiting(t *testing.T) {
	values := with(withCollector, map[string]string{"NEXUS_AGENT_RESUME_FROM": "use"})
	delete(values, "NEXUS_AGENT_WORKFLOW")
	s, err := parse(nil, env(values))
	if err != nil || s.ResumeFrom != "use" || s.SuspendStep != "waiting" {
		t.Fatalf("reprise : %+v (%v)", s, err)
	}
	values["NEXUS_AGENT_SUSPEND_STEP"] = "en-attente"
	if s, err := parse(nil, env(values)); err != nil || s.SuspendStep != "en-attente" {
		t.Fatalf("état de suspension : %q (%v)", s.SuspendStep, err)
	}
}

// Spec run-agent, « Opérateur en clair sous Docker Compose » : l'adresse de l'opérateur et le jeton suffisent ; une identité
// TLS se donne entière ou pas du tout.
func TestTheOperatorWithoutTLSNeedsTheTokenAndNoPartialIdentity(t *testing.T) {
	values := with(withOperator, nil)
	for _, name := range []string{"NEXUS_AGENT_TLS_CERT", "NEXUS_AGENT_TLS_KEY", "NEXUS_AGENT_TLS_CA"} {
		delete(values, name)
	}
	s, err := parse(nil, env(values))
	if err != nil || s.Endpoint != "operator:8443" || s.Token != "jeton-secret" || s.CertFile != "" {
		t.Fatalf("opérateur sans TLS : %+v (%v)", s, err)
	}
	var usage *UsageError
	partial := with(values, map[string]string{"NEXUS_AGENT_TLS_CERT": "/tls/tls.crt"})
	if _, err := parse(nil, env(partial)); !errors.As(err, &usage) || usage.Variable != "NEXUS_AGENT_TLS_KEY" {
		t.Errorf("identité TLS partielle : %v", err)
	}
	delete(values, "NEXUS_AGENT_TOKEN")
	if _, err := parse(nil, env(values)); !errors.As(err, &usage) || usage.Variable != "NEXUS_AGENT_TOKEN" {
		t.Errorf("sans jeton : %v", err)
	}
}
