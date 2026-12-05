package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/gplanchat/susan/internal/susancli/application"
	"github.com/gplanchat/susan/internal/susancli/domain"
)

const testEndpoint = "http://127.0.0.1:8090"

// Every error code of the table of design D7 exits with 2.
var errorCodes = []string{
	"usage", "config_missing", "config_invalid", "config_insecure", "insecure_endpoint", "unreachable",
	"operator_unreachable", "unauthorized", "project_unknown", "input_invalid", "run_unknown", "run_terminal",
	"item_unknown", "item_ambiguous", "item_mismatch", "run_not_started", "operator_unauthorized",
	"solo_docker_missing", "solo_not_running", "solo_token_missing",
}

func TestExitCodesFollowTheContract(t *testing.T) {
	for _, code := range errorCodes {
		if got := ExitFor(code); got != 2 {
			t.Errorf("%s: exit %d, want 2", code, got)
		}
	}
}

// Scenario "Codes réservés": no code, known or not, exits with 3 or 4.
func TestNoCodeExitsWithAReservedValue(t *testing.T) {
	for _, code := range append(errorCodes, "teapot", "") {
		if got := ExitFor(code); got == 3 || got == 4 {
			t.Errorf("%q: exit %d is reserved", code, got)
		}
	}
	for _, err := range []error{
		&ConfigMissingError{},
		&application.DashboardError{Code: "run_unknown", Subject: "r"},
		&application.DashboardError{Code: "teapot"},
		errors.New("boom"),
	} {
		if f := Describe(err, testEndpoint); f.Exit == 3 || f.Exit == 4 {
			t.Errorf("%v: exit %d is reserved", err, f.Exit)
		}
	}
}

func TestDescribeMapsEveryClientError(t *testing.T) {
	cause := errors.New("open conf/susan/config.json: permission denied")
	cases := []struct {
		err  error
		code string
	}{
		{&UsageError{Message: "Option inconnue."}, "usage"},
		{&ConfigMissingError{}, "config_missing"},
		{&ConfigFileError{Path: "conf/susan/config.json", Err: cause}, "config_invalid"},
		{&ConfigFileError{Err: cause}, "config_invalid"},
		{&domain.InvalidEndpointError{}, "config_invalid"},
		{&domain.InsecureEndpointError{Host: "operator.example.test"}, "insecure_endpoint"},
		{fmt.Errorf("wrapped: %w", &ConfigMissingError{}), "config_missing"},
	}
	for _, c := range cases {
		f := Describe(c.err, testEndpoint)
		if f.Code != c.code || f.Exit != 2 {
			t.Errorf("%T: got %+v, want code %s and exit 2", c.err, f, c.code)
		}
		if f.Title == "" || f.Hint == "" {
			t.Errorf("%T: a failure says what happened and what to do: %+v", c.err, f)
		}
	}
}

// Every code of the dashboard keeps its code and exits with 2.
func TestDescribeKeepsTheCodesOfTheDashboard(t *testing.T) {
	for _, code := range []string{
		"unauthorized", "unreachable", "operator_unreachable", "operator_unauthorized", "project_unknown", "input_invalid",
		"run_unknown", "run_terminal", "item_unknown", "item_ambiguous", "item_mismatch", "run_not_started",
	} {
		f := Describe(&application.DashboardError{Code: code, Subject: "s", Change: "c", Items: []string{"i"}}, testEndpoint)
		if f.Code != code || f.Exit != 2 || f.Title == "" || f.Hint == "" {
			t.Errorf("%s: got %+v", code, f)
		}
	}
}

// Scenario "Tableau de bord injoignable": the text cites the configured address.
func TestUnreachableCitesTheAddress(t *testing.T) {
	f := Describe(&application.DashboardError{Code: "unreachable", Err: errors.New("connection refused")}, testEndpoint)
	if f.Code != "unreachable" || f.Exit != 2 || !strings.Contains(f.Title, testEndpoint) {
		t.Fatalf("got %+v, want the address %s in the title", f, testEndpoint)
	}
	if want := "Le tableau de bord n'a pas répondu à " + testEndpoint; !strings.HasPrefix(f.Title, want) {
		t.Errorf("title %q, want it to start with %q", f.Title, want)
	}
	if f := Describe(&application.DashboardError{Code: "unreachable"}, ""); f.Title != "Le tableau de bord n'a pas répondu." {
		t.Errorf("without an address: title %q", f.Title)
	}
}

// Anything the client did not foresee reads as unreachable, cites the address, and its text stays out of the output.
func TestDescribeHidesWhatItDoesNotKnow(t *testing.T) {
	f := Describe(errors.New("panic: nil pointer at internal/secret.go:42"), testEndpoint)
	if f.Code != "unreachable" || f.Exit != 2 {
		t.Fatalf("got %+v", f)
	}
	if !strings.Contains(f.Title, "Le tableau de bord ne répond pas à "+testEndpoint) {
		t.Errorf("title %q does not cite the address", f.Title)
	}
	if strings.Contains(f.Title+f.Hint, "secret.go") || strings.Contains(f.Title+f.Hint, "nil pointer") {
		t.Fatalf("internal detail leaked: %+v", f)
	}
}

// Scenario "Opérateur injoignable derrière le tableau de bord".
func TestOperatorUnreachableIsNotTheDashboardUnreachable(t *testing.T) {
	op := Describe(&application.DashboardError{Code: "operator_unreachable"}, testEndpoint)
	dash := Describe(&application.DashboardError{Code: "unreachable"}, testEndpoint)
	if op.Code != "operator_unreachable" || op.Exit != 2 || op.Title == dash.Title {
		t.Fatalf("got %+v, unreachable %+v", op, dash)
	}
	if !strings.Contains(op.Hint, "docker compose ps") {
		t.Errorf("hint %q does not cite docker compose ps", op.Hint)
	}
}

// Scenario "Jeton de l'opérateur refusé": the client token is not the problem, login would change nothing.
func TestOperatorUnauthorizedDoesNotSendToLogin(t *testing.T) {
	f := Describe(&application.DashboardError{Code: "operator_unauthorized"}, testEndpoint)
	if f.Code != "operator_unauthorized" || f.Exit != 2 {
		t.Fatalf("got %+v", f)
	}
	if f.Title != "Le tableau de bord n'a pas pu s'authentifier auprès de l'opérateur." {
		t.Errorf("title %q", f.Title)
	}
	if strings.Contains(f.Title+f.Hint, "susan solo login") || !strings.Contains(f.Hint, "docker compose restart dashboard") {
		t.Errorf("hint %q", f.Hint)
	}
}

// Scenario "Jeton client refusé".
func TestUnauthorizedSendsToLoginOrTheToken(t *testing.T) {
	f := Describe(&application.DashboardError{Code: "unauthorized"}, testEndpoint)
	if f.Code != "unauthorized" || f.Exit != 2 || f.Title != "Le jeton client est absent ou ne correspond pas à celui du tableau de bord." {
		t.Fatalf("got %+v", f)
	}
	if !strings.Contains(f.Hint, "susan solo login") || !strings.Contains(f.Hint, "SUSAN_TOKEN") {
		t.Errorf("hint %q", f.Hint)
	}
}

// Scenario "Item inconnu".
func TestItemUnknownCitesTheItem(t *testing.T) {
	f := Describe(&application.DashboardError{Code: "item_unknown", Subject: "item-x"}, testEndpoint)
	if f.Code != "item_unknown" || f.Exit != 2 || !strings.Contains(f.Title, "item-x") || !strings.Contains(f.Hint, "page des items") {
		t.Fatalf("got %+v", f)
	}
}

// Scenario "Plusieurs items pour un change".
func TestItemAmbiguousCitesTheChangeAndTheItems(t *testing.T) {
	f := Describe(&application.DashboardError{Code: "item_ambiguous", Subject: "p", Change: "c-42", Items: []string{"item-a", "item-b"}}, testEndpoint)
	if f.Code != "item_ambiguous" || f.Exit != 2 {
		t.Fatalf("got %+v", f)
	}
	for _, want := range []string{"c-42", "item-a", "item-b"} {
		if !strings.Contains(f.Title, want) {
			t.Errorf("title %q does not cite %s", f.Title, want)
		}
	}
	if !strings.Contains(f.Hint, "--item") {
		t.Errorf("hint %q does not cite --item", f.Hint)
	}
}

// Scenario "Item d'un autre projet".
func TestItemMismatchCitesTheItem(t *testing.T) {
	f := Describe(&application.DashboardError{Code: "item_mismatch", Subject: "item-abc"}, testEndpoint)
	if f.Code != "item_mismatch" || f.Exit != 2 || !strings.Contains(f.Title, "item-abc") || !strings.Contains(f.Hint, "--item") {
		t.Fatalf("got %+v", f)
	}
}

func TestRunNotStartedWithARefusalGivesItsTitleAndHint(t *testing.T) {
	refusal := &application.Refusal{Code: "credentials_missing", Title: "Les identifiants du projet manquent.", Hint: "Ajoutez-les au projet."}
	f := Describe(&application.DashboardError{Code: "run_not_started", Refusal: refusal}, testEndpoint)
	if f.Code != "run_not_started" || f.Exit != 2 {
		t.Fatalf("got %+v", f)
	}
	if !strings.HasPrefix(f.Title, "L'opérateur a rendu un refus pour la commande de run.") || !strings.Contains(f.Title, refusal.Title) {
		t.Errorf("title %q", f.Title)
	}
	if f.Hint != refusal.Hint {
		t.Errorf("hint %q, want %q", f.Hint, refusal.Hint)
	}
}

func TestRunNotStartedWithoutRefusalGivesTheDefaultText(t *testing.T) {
	f := Describe(&application.DashboardError{Code: "run_not_started"}, testEndpoint)
	if f.Code != "run_not_started" || f.Exit != 2 || f.Title != "L'opérateur n'a pas démarré le run." {
		t.Fatalf("got %+v", f)
	}
	if f.Hint != "La page des runs du tableau de bord montre le motif ou l'erreur ; corrigez-le, puis relancez la commande." {
		t.Errorf("hint %q", f.Hint)
	}
}

// Scenario "Adresse absente".
func TestMissingConfigurationSaysHowToConnect(t *testing.T) {
	f := Describe(&ConfigMissingError{}, "")
	if f.Code != "config_missing" || f.Exit != 2 {
		t.Fatalf("got %+v", f)
	}
	for _, want := range []string{"docker compose up -d", "~/.susan", "susan solo login", "--project nexus-local", "SUSAN_ENDPOINT", "SUSAN_TOKEN"} {
		if !strings.Contains(f.Hint, want) {
			t.Errorf("hint %q does not cite %s", f.Hint, want)
		}
	}
}

// Scenario "Fichier de configuration invalide": the text cites the file and the command that rewrites it.
func TestInvalidConfigurationFileCitesItsPath(t *testing.T) {
	f := Describe(&ConfigFileError{Path: "/x/susan/config.json", Err: errors.New("permission denied")}, "")
	if f.Code != "config_invalid" || f.Exit != 2 {
		t.Fatalf("got %+v", f)
	}
	if !strings.Contains(f.Title+f.Hint, "/x/susan/config.json") || !strings.Contains(f.Hint, "susan solo login") {
		t.Errorf("got %+v", f)
	}
}

func TestConfigurationDirectoryNotFound(t *testing.T) {
	f := Describe(&ConfigFileError{Err: errors.New("neither $XDG_CONFIG_HOME nor $HOME is defined")}, "")
	if f.Code != "config_invalid" || f.Exit != 2 || !strings.Contains(f.Hint, "XDG_CONFIG_HOME") || !strings.Contains(f.Hint, "HOME") {
		t.Fatalf("got %+v", f)
	}
}

// Scenario "Point d'accès en clair", and an address that is no URL.
func TestEndpointErrorsSayHowToFixTheAddress(t *testing.T) {
	for _, err := range []error{&domain.InvalidEndpointError{}, &domain.InsecureEndpointError{Host: "example.test"}} {
		f := Describe(err, "")
		if f.Exit != 2 || (!strings.Contains(f.Title+f.Hint, "SUSAN_ENDPOINT") && !strings.Contains(f.Title+f.Hint, "https://")) {
			t.Errorf("%T: got %+v", err, f)
		}
	}
}

// No text shows the cause of an error.
func TestNoFailureTextCarriesACause(t *testing.T) {
	cause := errors.New("permission denied")
	for _, err := range []error{
		&ConfigFileError{Path: "conf/susan/config.json", Err: cause},
		&ConfigFileError{Err: cause},
		&application.DashboardError{Code: "unreachable", Err: cause},
		&application.DashboardError{Code: "operator_unreachable", Err: cause},
	} {
		f := Describe(err, testEndpoint)
		if text := f.Title + f.Hint; strings.Contains(text, "permission denied") {
			t.Errorf("%T: %q", err, text)
		}
	}
}

// A command line error with no message still says what happened.
func TestUsageWithoutMessageStillSaysSomething(t *testing.T) {
	f := Describe(&UsageError{}, "")
	if f.Code != "usage" || f.Title == "" || !strings.Contains(f.Hint, "susan --help") {
		t.Fatalf("got %+v", f)
	}
}

func TestWriteJSONFollowsTheErrorSchema(t *testing.T) {
	var out bytes.Buffer
	f := Describe(&ConfigMissingError{}, "")
	if err := f.Write(&out, true); err != nil {
		t.Fatal(err)
	}
	var got struct {
		Error struct{ Code, Title, Hint string } `json:"error"`
	}
	dec := json.NewDecoder(bytes.NewReader(out.Bytes()))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&got); err != nil {
		t.Fatalf("%v: %s", err, out.String())
	}
	if got.Error.Code != "config_missing" || got.Error.Title != f.Title || got.Error.Hint != f.Hint {
		t.Fatalf("got %+v", got)
	}
	if strings.Count(out.String(), "\n") != 1 {
		t.Fatalf("one JSON line expected: %q", out.String())
	}
}

func TestWriteTextGivesTitleThenHint(t *testing.T) {
	var out bytes.Buffer
	f := Describe(&domain.InsecureEndpointError{Host: "operator.example.test"}, "")
	if err := f.Write(&out, false); err != nil {
		t.Fatal(err)
	}
	if want := f.Title + "\n" + f.Hint + "\n"; out.String() != want {
		t.Fatalf("got %q, want %q", out.String(), want)
	}
}

// No text the client shows names the old command, its variables or its configuration file.
func TestNoTextNamesTheOldCommand(t *testing.T) {
	errs := []error{
		&UsageError{},
		&ConfigMissingError{},
		&ConfigFileError{Path: "conf/susan/config.json", Err: errors.New("boom")},
		&ConfigFileError{Err: errors.New("boom")},
		&ConfigInsecureError{Path: "conf/susan/config.json"},
		&domain.InvalidEndpointError{},
		&domain.InsecureEndpointError{Host: "example.test"},
		errors.New("boom"),
		&application.DashboardError{Code: "run_not_started", Refusal: &application.Refusal{Code: "x", Title: "t", Hint: "h"}},
	}
	for _, code := range errorCodes {
		errs = append(errs, &application.DashboardError{Code: code, Subject: "s", Change: "c", Items: []string{"i"}})
	}
	for _, err := range errs {
		f := Describe(err, testEndpoint)
		for _, text := range []string{err.Error(), f.Title, f.Hint} {
			if strings.Contains(strings.ToLower(text), "flowctl") {
				t.Errorf("%T (%s): %q names flowctl", err, f.Code, text)
			}
		}
	}
}

// Scenario "Fichier lisible par tous": exit code 2, and the hint gives the command that closes the file.
func TestInsecureConfigurationFile(t *testing.T) {
	f := Describe(&ConfigInsecureError{Path: "conf/susan/config.json"}, "")
	if f.Code != "config_insecure" || f.Exit != 2 || ExitFor("config_insecure") != 2 {
		t.Fatalf("got %+v, want code config_insecure and exit 2", f)
	}
	if !strings.Contains(f.Hint, "chmod 600") {
		t.Fatalf("hint %q does not cite chmod 600", f.Hint)
	}
}
