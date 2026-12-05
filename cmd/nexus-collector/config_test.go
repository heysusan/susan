package main

import (
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

var complete = map[string]string{
	"NEXUS_COLLECTOR_RUN_ID": "run-1", "NEXUS_COLLECTOR_TOKEN": "s3cret", "NEXUS_COLLECTOR_ENDPOINT": "operator:8443",
	"NEXUS_COLLECTOR_TLS_CERT": "/tls/tls.crt", "NEXUS_COLLECTOR_TLS_KEY": "/tls/tls.key", "NEXUS_COLLECTOR_TLS_CA": "/tls/ca.crt",
	"NEXUS_COLLECTOR_SOCKET": "/run/nexus/collector.sock", "NEXUS_COLLECTOR_JOURNAL_DIR": "/var/lib/nexus/journal",
}

func env(values map[string]string) func(string) string {
	return func(key string) string { return values[key] }
}

func with(extra map[string]string) map[string]string {
	out := map[string]string{}
	for k, v := range complete {
		out[k] = v
	}
	for k, v := range extra {
		out[k] = v
	}
	return out
}

func TestTheSettingsComeFromTheEnvironmentOfThePod(t *testing.T) {
	s, err := parse(nil, env(complete))
	if err != nil {
		t.Fatal(err)
	}
	want := Settings{RunID: "run-1", Token: "s3cret", Endpoint: "operator:8443", CertFile: "/tls/tls.crt", KeyFile: "/tls/tls.key", CAFile: "/tls/ca.crt",
		Socket: "/run/nexus/collector.sock", JournalDir: "/var/lib/nexus/journal", StatesDir: filepath.Join(".local", "share", "awf", "states"), Heartbeat: 10 * time.Second, DrainMax: 24 * time.Hour}
	if s != want {
		t.Errorf("réglages : %+v", s)
	}
}

func TestAMissingVariableIsNamedByAPropertyNotByTheMessage(t *testing.T) {
	for name := range complete {
		values := with(nil)
		delete(values, name)
		_, err := parse(nil, env(values))
		var usage *UsageError
		if !errors.As(err, &usage) || usage.Variable != name {
			t.Errorf("%s absente : %v", name, err)
			continue
		}
		if strings.Contains(err.Error(), name) || strings.Contains(err.Error(), "s3cret") {
			t.Errorf("le message cite la variable ou une valeur : %q", err.Error())
		}
	}
}

func TestTheStatesDirectoryDefaultsToTheAwfStorage(t *testing.T) {
	for want, extra := range map[string]map[string]string{
		"/xdg/awf/states":                   {"XDG_DATA_HOME": "/xdg"},
		"/run-home/.local/share/awf/states": {"HOME": "/run-home"},
		"/state/awf":                        {"NEXUS_COLLECTOR_STATES_DIR": "/state/awf", "XDG_DATA_HOME": "/xdg"},
	} {
		s, err := parse(nil, env(with(extra)))
		if err != nil || s.StatesDir != want {
			t.Errorf("dossier d'état : %q (%v), attendu %q", s.StatesDir, err, want)
		}
	}
}

func TestTheHeartbeatIntervalDefaultsToTenSecondsAndCanBeSet(t *testing.T) {
	s, err := parse(nil, env(with(map[string]string{"NEXUS_COLLECTOR_HEARTBEAT": "3s"})))
	if err != nil || s.Heartbeat != 3*time.Second {
		t.Fatalf("battement : %v (%v)", s.Heartbeat, err)
	}
}

func TestAHeartbeatIntervalThatIsNotADurationAboveZeroIsAUsageErrorWithoutItsValue(t *testing.T) {
	for _, raw := range []string{"vite", "0s", "-5s"} {
		_, err := parse(nil, env(with(map[string]string{"NEXUS_COLLECTOR_HEARTBEAT": raw})))
		var usage *UsageError
		if !errors.As(err, &usage) || usage.Variable != "NEXUS_COLLECTOR_HEARTBEAT" || strings.Contains(err.Error(), raw) {
			t.Errorf("battement %q : %v", raw, err)
		}
	}
}

// Le rattrapage n'ouvre pas de socket : --drain n'exige pas son réglage, et sa durée maximale est de 24 h par défaut.
func TestTheDrainModeNeedsNoSocketAndLastsADayAtMost(t *testing.T) {
	values := with(nil)
	delete(values, "NEXUS_COLLECTOR_SOCKET")
	s, err := parse([]string{"--drain"}, env(values))
	if err != nil || !s.Drain || s.DrainMax != 24*time.Hour {
		t.Fatalf("rattrapage : %+v (%v)", s, err)
	}
	values["NEXUS_COLLECTOR_DRAIN_MAX"] = "90m"
	if s, err := parse([]string{"--drain"}, env(values)); err != nil || s.DrainMax != 90*time.Minute {
		t.Fatalf("durée réglée : %v (%v)", s.DrainMax, err)
	}
	if s, err := parse(nil, env(complete)); err != nil || s.Drain {
		t.Fatalf("sans option : %+v (%v)", s, err)
	}
}

func TestAnUnknownOptionOrAnInvalidDrainDurationIsAUsageErrorWithoutItsValue(t *testing.T) {
	var usage *UsageError
	if _, err := parse([]string{"--vite"}, env(complete)); !errors.As(err, &usage) || strings.Contains(err.Error(), "vite") {
		t.Errorf("option inconnue : %v", err)
	}
	for _, raw := range []string{"demain", "0s"} {
		_, err := parse([]string{"--drain"}, env(with(map[string]string{"NEXUS_COLLECTOR_DRAIN_MAX": raw})))
		if !errors.As(err, &usage) || usage.Variable != "NEXUS_COLLECTOR_DRAIN_MAX" || strings.Contains(err.Error(), raw) {
			t.Errorf("durée %q : %v", raw, err)
		}
	}
}
