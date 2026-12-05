package main

import (
	"bytes"
	"errors"
	"log/slog"
	"strings"
	"testing"
)

// only is an environment that holds these variables and nothing else.
func only(values map[string]string) func(string) string {
	return func(name string) string { return values[name] }
}

// Spec operator-engine, « Moteur choisi au démarrage ».
func TestTheEngineIsReadFromItsVariable(t *testing.T) {
	for value, want := range map[string]Engine{"kubernetes": EngineKubernetes, "docker": EngineDocker} {
		got, err := parseEngine(only(map[string]string{"NEXUS_OPERATOR_ENGINE": value}))
		if err != nil || got != want {
			t.Errorf("%q: got %q, %v", value, got, err)
		}
	}
}

// Scénario « Variable absente » : aucun moteur par défaut.
func TestWithoutAnEngineTheOperatorDoesNotStartAndNamesTheVariableAndItsValues(t *testing.T) {
	_, err := parseEngine(only(nil))

	var usage *UsageError
	var unknown *unknownEngineError
	if !errors.As(err, &usage) || usage.Variable != "NEXUS_OPERATOR_ENGINE" || !errors.As(err, &unknown) {
		t.Fatalf("got %v, want a UsageError on NEXUS_OPERATOR_ENGINE that carries the allowed values", err)
	}
	if got := strings.Join(unknown.Allowed, ","); got != "kubernetes,docker" {
		t.Errorf("allowed values %q", got)
	}
}

// Scénario « Valeur inconnue » : l'erreur nomme la variable et n'affiche aucune valeur de réglage.
func TestAnUnknownEngineIsRefusedWithoutShowingAnySetting(t *testing.T) {
	var logs bytes.Buffer
	log := slog.New(slog.NewJSONHandler(&logs, nil))

	_, err := parseEngine(only(map[string]string{"NEXUS_OPERATOR_ENGINE": "podman", "NEXUS_OPERATOR_API_TOKEN_FILE": "/secret/path"}))
	reportUsage(log, err)

	var usage *UsageError
	if !errors.As(err, &usage) || usage.Variable != "NEXUS_OPERATOR_ENGINE" {
		t.Fatalf("got %v, want a UsageError on NEXUS_OPERATOR_ENGINE", err)
	}
	out := logs.String()
	for _, want := range []string{`"variable":"NEXUS_OPERATOR_ENGINE"`, "kubernetes", "docker"} {
		if !strings.Contains(out, want) {
			t.Errorf("the log lacks %s: %s", want, out)
		}
	}
	if strings.Contains(out, "podman") || strings.Contains(out, "/secret/path") || strings.Contains(err.Error(), "podman") {
		t.Errorf("the log or the message shows a value: %s", out)
	}
}

func TestTheValueOfTheEngineIsNotGuessedFromItsCaseOrItsSpaces(t *testing.T) {
	for _, value := range []string{"Kubernetes", " docker", "k8s", "kubernetes,docker"} {
		if _, err := parseEngine(only(map[string]string{"NEXUS_OPERATOR_ENGINE": value})); err == nil {
			t.Errorf("%q is accepted", value)
		}
	}
}

// With the docker engine the settings of the docker engine are read, and none of the kubernetes engine: a missing one is
// named.
func TestTheDockerEngineReadsItsOwnSettings(t *testing.T) {
	err := start(EngineDocker, only(nil), nil, slog.New(slog.NewJSONHandler(&bytes.Buffer{}, nil)))

	var usage *UsageError
	if !errors.As(err, &usage) || usage.Variable != "NEXUS_OPERATOR_DATABASE" {
		t.Fatalf("got %v, want the UsageError of the first missing setting of the docker engine", err)
	}
}

// With the kubernetes engine the settings are read as before: a missing one is still named.
func TestTheKubernetesEngineStillReadsItsSettings(t *testing.T) {
	err := start(EngineKubernetes, only(nil), nil, slog.New(slog.NewJSONHandler(&bytes.Buffer{}, nil)))

	var usage *UsageError
	if !errors.As(err, &usage) || usage.Variable != "NEXUS_OPERATOR_COLLECTOR_IMAGE" {
		t.Fatalf("got %v, want the UsageError of the first missing setting of the kubernetes engine", err)
	}
}
