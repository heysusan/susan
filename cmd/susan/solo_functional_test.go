package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// soloRun is one solo command line run in a temporary configuration directory, with a simulated token reader.
type soloRun struct {
	code        int
	out, errOut string
	dir         string // the configuration directory
	projects    []string
	opened      bool
}

func runSolo(t *testing.T, token []byte, tokenErr error, configDirErr error, args ...string) soloRun {
	t.Helper()
	r := soloRun{dir: t.TempDir()}
	var out, errOut bytes.Buffer
	r.code = Execute(context.Background(), args, Deps{
		Open: func() (Session, error) {
			r.opened = true
			return Session{}, errors.New("Open must not be called by solo login")
		},
		Stdout: &out, Stderr: &errOut,
		ConfigDir: func() (string, error) {
			if configDirErr != nil {
				return "", configDirErr
			}
			return r.dir, nil
		},
		SoloToken: func(_ context.Context, project string) ([]byte, error) {
			r.projects = append(r.projects, project)
			return token, tokenErr
		},
	})
	r.out, r.errOut = out.String(), errOut.String()
	return r
}

func (r soloRun) configPath() string { return filepath.Join(r.dir, "susan", "config.json") }

func readConfig(t *testing.T, path string) map[string]any {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	var got map[string]any
	if err := json.Unmarshal(data, &got); err != nil {
		t.Fatalf("%s is not JSON: %v (%q)", path, err, data)
	}
	return got
}

func assertNoConfigWritten(t *testing.T, r soloRun) {
	t.Helper()
	entries, err := os.ReadDir(filepath.Join(r.dir, "susan"))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Errorf("susan/ holds %d entries, want none written", len(entries))
	}
}

func errorCode(t *testing.T, stderr string) string {
	t.Helper()
	var got struct {
		Error struct{ Code, Hint string } `json:"error"`
	}
	if err := json.Unmarshal([]byte(stderr), &got); err != nil {
		t.Fatalf("stderr is not a JSON error: %v (%q)", err, stderr)
	}
	return got.Error.Code
}

// Scenarios "Connexion par défaut à l'édition Solo" and "Édition Solo lancée".
func TestSoloLoginWithoutOptionWritesTheDefaultEndpointAndTheToken(t *testing.T) {
	r := runSolo(t, []byte("tok\n"), nil, nil, "solo", "login")
	if r.code != 0 {
		t.Fatalf("code = %d, want 0 (stderr %q)", r.code, r.errOut)
	}
	if !reflect.DeepEqual(r.projects, []string{"susan"}) {
		t.Errorf("SoloToken received %v, want [susan]", r.projects)
	}
	want := map[string]any{"endpoint": "http://127.0.0.1:8090", "token": "tok"}
	if got := readConfig(t, r.configPath()); !reflect.DeepEqual(got, want) {
		t.Errorf("config.json = %v, want %v", got, want)
	}
	if info, err := os.Stat(r.configPath()); err != nil || info.Mode().Perm() != 0o600 {
		t.Errorf("config.json mode = %v (%v), want 0600", info.Mode().Perm(), err)
	}
	if info, err := os.Stat(filepath.Join(r.dir, "susan")); err != nil || info.Mode().Perm() != 0o700 {
		t.Errorf("susan/ mode = %v (%v), want 0700", info.Mode().Perm(), err)
	}
	if !strings.Contains(r.out, r.configPath()) {
		t.Errorf("stdout = %q, want the path of the file", r.out)
	}
	if strings.Contains(r.out+r.errOut, "tok") {
		t.Errorf("the output shows the token: %q %q", r.out, r.errOut)
	}
	if r.opened {
		t.Error("solo login called Deps.Open")
	}
}

// Scenario "Stack de développement".
func TestSoloLoginPassesTheNamedProjectToTheTokenReader(t *testing.T) {
	r := runSolo(t, []byte("tok"), nil, nil, "solo", "login", "--project", "nexus-local")
	if r.code != 0 || !reflect.DeepEqual(r.projects, []string{"nexus-local"}) {
		t.Errorf("code = %d, SoloToken received %v, want 0 and [nexus-local] (stderr %q)", r.code, r.projects, r.errOut)
	}
}

// Scenario "Adresse donnée à la connexion".
func TestSoloLoginWritesTheGivenEndpoint(t *testing.T) {
	r := runSolo(t, []byte("tok"), nil, nil, "solo", "login", "--endpoint", "https://dashboard.example.test")
	if r.code != 0 {
		t.Fatalf("code = %d, want 0 (stderr %q)", r.code, r.errOut)
	}
	if got := readConfig(t, r.configPath())["endpoint"]; got != "https://dashboard.example.test" {
		t.Errorf("endpoint = %v, want https://dashboard.example.test", got)
	}
}

// Scenario "Adresse donnée à la connexion", plain http:// outside the loopback.
func TestSoloLoginRejectsAnInsecureEndpointWithoutWriting(t *testing.T) {
	r := runSolo(t, []byte("tok"), nil, nil, "solo", "login", "--endpoint", "http://example.test", "--output", "json")
	if r.code != 2 || errorCode(t, r.errOut) != "insecure_endpoint" {
		t.Errorf("code = %d, stderr = %q, want 2 and insecure_endpoint", r.code, r.errOut)
	}
	assertNoConfigWritten(t, r)
}

func TestSoloWithoutLoginIsAUsageError(t *testing.T) {
	for _, args := range [][]string{{"solo"}, {"solo", "logout"}} {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			r := runSolo(t, []byte("tok"), nil, nil, append(args, "--output", "json")...)
			if r.code != 2 || errorCode(t, r.errOut) != "usage" {
				t.Errorf("code = %d, stderr = %q, want 2 and usage", r.code, r.errOut)
			}
			if len(r.projects) != 0 {
				t.Errorf("SoloToken was called with %v", r.projects)
			}
		})
	}
}

func TestSoloLoginHelpPrintsTheHelpWithoutReadingTheToken(t *testing.T) {
	for _, flag := range []string{"--help", "-h"} {
		t.Run(flag, func(t *testing.T) {
			r := runSolo(t, []byte("tok"), nil, nil, "solo", "login", flag)
			if r.code != 0 || !strings.Contains(r.out, "solo login") {
				t.Errorf("code = %d, stdout = %q, want 0 and the help of solo login", r.code, r.out)
			}
			if len(r.projects) != 0 {
				t.Errorf("SoloToken was called with %v", r.projects)
			}
			assertNoConfigWritten(t, r)
		})
	}
}

// Scenarios "Édition Solo arrêtée", "Docker absent" and "Volume sans jeton client".
func TestSoloLoginTokenFailuresWriteNothing(t *testing.T) {
	for _, c := range []struct {
		err  error
		code string
	}{
		{&SoloDockerMissingError{}, "solo_docker_missing"},
		{&SoloNotRunningError{Project: "susan"}, "solo_not_running"},
		{&SoloTokenMissingError{}, "solo_token_missing"},
	} {
		t.Run(c.code, func(t *testing.T) {
			r := runSolo(t, nil, c.err, nil, "solo", "login", "--output", "json")
			if r.code != 2 || errorCode(t, r.errOut) != c.code {
				t.Errorf("code = %d, stderr = %q, want 2 and %s", r.code, r.errOut, c.code)
			}
			assertNoConfigWritten(t, r)
		})
	}
}

// Scenario "Dossier de configuration introuvable".
func TestSoloLoginWithoutConfigurationDirectoryWritesNothing(t *testing.T) {
	r := runSolo(t, []byte("tok"), nil, errors.New("neither $XDG_CONFIG_HOME nor $HOME are defined"), "solo", "login", "--output", "json")
	if r.code != 2 || errorCode(t, r.errOut) != "config_invalid" {
		t.Fatalf("code = %d, stderr = %q, want 2 and config_invalid", r.code, r.errOut)
	}
	if !strings.Contains(r.errOut, "XDG_CONFIG_HOME") || !strings.Contains(r.errOut, "HOME") {
		t.Errorf("stderr = %q, want a hint citing XDG_CONFIG_HOME and HOME", r.errOut)
	}
	assertNoConfigWritten(t, r)
}

// Scenario "Configuration existante remplacée".
func TestSoloLoginReplacesAnExistingConfigurationWhole(t *testing.T) {
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "susan"), 0o700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "susan", "config.json")
	old := `{"endpoint": "https://old.example.test", "token": "old", "extra": true}`
	if err := os.WriteFile(path, []byte(old), 0o600); err != nil {
		t.Fatal(err)
	}
	var out, errOut bytes.Buffer
	code := Execute(context.Background(), []string{"solo", "login"}, Deps{
		Stdout: &out, Stderr: &errOut,
		ConfigDir: func() (string, error) { return dir, nil },
		SoloToken: func(context.Context, string) ([]byte, error) { return []byte("tok"), nil },
	})
	if code != 0 {
		t.Fatalf("code = %d, want 0 (stderr %q)", code, errOut.String())
	}
	want := map[string]any{"endpoint": "http://127.0.0.1:8090", "token": "tok"}
	if got := readConfig(t, path); !reflect.DeepEqual(got, want) {
		t.Errorf("config.json = %v, want %v", got, want)
	}
	entries, err := os.ReadDir(filepath.Join(dir, "susan"))
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 {
		names := make([]string, 0, len(entries))
		for _, e := range entries {
			names = append(names, e.Name())
		}
		t.Errorf("susan/ holds %v, want only config.json", names)
	}
}

// Scenario "Sortie JSON de la connexion".
func TestSoloLoginJSONOutputGivesTheLoginShapeWithoutTheToken(t *testing.T) {
	r := runSolo(t, []byte("tok\n"), nil, nil, "solo", "login", "--output", "json")
	if r.code != 0 {
		t.Fatalf("code = %d, want 0 (stderr %q)", r.code, r.errOut)
	}
	var got map[string]map[string]string
	if err := json.Unmarshal([]byte(r.out), &got); err != nil {
		t.Fatalf("stdout is not JSON: %v (%q)", err, r.out)
	}
	want := map[string]map[string]string{"login": {"endpoint": "http://127.0.0.1:8090", "config": r.configPath()}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("stdout = %v, want %v", got, want)
	}
	if strings.Contains(r.out, "tok") {
		t.Errorf("stdout shows the token: %q", r.out)
	}
}
