package main

import (
	"errors"
	"io/fs"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gplanchat/susan/internal/susancli/domain"
)

func environ(values map[string]string) func(string) string {
	return func(k string) string { return values[k] }
}

// file is a file of the fake disk: its content and its permission bits.
type file struct {
	content string
	mode    fs.FileMode
}

type fileInfo struct {
	name string
	mode fs.FileMode
}

func (i fileInfo) Name() string       { return i.name }
func (i fileInfo) Size() int64        { return 0 }
func (i fileInfo) Mode() fs.FileMode  { return i.mode }
func (i fileInfo) ModTime() time.Time { return time.Time{} }
func (i fileInfo) IsDir() bool        { return false }
func (i fileInfo) Sys() any           { return nil }

// disk serves a fixed set of files and records every path that stat and read receive; any other path is absent.
type disk struct {
	files        map[string]file
	stats, reads []string
}

func (d *disk) stat(path string) (fs.FileInfo, error) {
	d.stats = append(d.stats, path)
	if f, ok := d.files[path]; ok {
		return fileInfo{name: filepath.Base(path), mode: f.mode}, nil
	}
	return nil, &fs.PathError{Op: "stat", Path: path, Err: fs.ErrNotExist}
}

func (d *disk) read(path string) ([]byte, error) {
	d.reads = append(d.reads, path)
	if f, ok := d.files[path]; ok {
		return []byte(f.content), nil
	}
	return nil, &fs.PathError{Op: "open", Path: path, Err: fs.ErrNotExist}
}

func (d *disk) load(env map[string]string) (Settings, error) {
	return LoadSettings(environ(env), dir, d.read, d.stat)
}

// configured is a disk holding only susan/config.json.
func configured(content string, mode fs.FileMode) *disk {
	return &disk{files: map[string]file{configFile: {content: content, mode: mode}}}
}

const dir = "/home/u/.config"

var configFile = filepath.Join(dir, "susan", "config.json")

const bothKeys = `{"endpoint": "http://127.0.0.1:8090", "token": "t"}`

// Scenario "Variable prioritaire": with both variables set, the file is neither stat'ed nor read.
func TestBothVariablesTouchNoFile(t *testing.T) {
	d := configured(bothKeys, 0o600)
	s, err := d.load(map[string]string{"SUSAN_ENDPOINT": "https://operator.example.test", "SUSAN_TOKEN": "tok"})
	if err != nil {
		t.Fatal(err)
	}
	if s.Endpoint.URL("/v1/runs") != "https://operator.example.test/v1/runs" || s.Token != "tok" {
		t.Fatalf("got %+v", s)
	}
	if len(d.stats)+len(d.reads) != 0 {
		t.Fatalf("stat %v, read %v: no file access expected", d.stats, d.reads)
	}
}

// Scenario "Variable prioritaire": the address of SUSAN_ENDPOINT wins over the one of the file.
func TestVariableWinsOverTheFileAddress(t *testing.T) {
	d := configured(`{"endpoint": "https://file.example.test", "token": "f"}`, 0o600)
	s, err := d.load(map[string]string{"SUSAN_ENDPOINT": "https://env.example.test", "SUSAN_TOKEN": "tok"})
	if err != nil {
		t.Fatal(err)
	}
	if s.Endpoint.URL("") != "https://env.example.test" || s.Token != "tok" {
		t.Fatalf("got %+v", s)
	}
}

// Scenario "Adresse absente": no variable and no file.
func TestNoAddressIsAMissingConfiguration(t *testing.T) {
	_, err := (&disk{}).load(nil)
	var missing *ConfigMissingError
	if !errors.As(err, &missing) {
		t.Fatalf("got %v, want ConfigMissingError", err)
	}
}

// Scenario "Adresse sans jeton": SUSAN_ENDPOINT alone and no file; the absent file is not read.
func TestAddressWithoutTokenIsAMissingConfiguration(t *testing.T) {
	d := &disk{}
	_, err := d.load(map[string]string{"SUSAN_ENDPOINT": "https://operator.example.test"})
	var missing *ConfigMissingError
	if !errors.As(err, &missing) {
		t.Fatalf("got %v, want ConfigMissingError", err)
	}
	if len(d.stats) != 1 || d.stats[0] != configFile {
		t.Fatalf("stat %v, want only %s", d.stats, configFile)
	}
	if len(d.reads) != 0 {
		t.Fatalf("read %v: an absent file is not read", d.reads)
	}
}

// Scenario "Adresse et jeton de sources différentes": address of the variable, token of a 0600 file.
func TestAddressFromVariableTokenFromFile(t *testing.T) {
	d := configured(`{"token": "t"}`, 0o600)
	s, err := d.load(map[string]string{"SUSAN_ENDPOINT": "https://operator.example.test"})
	if err != nil {
		t.Fatal(err)
	}
	if s.Endpoint.URL("") != "https://operator.example.test" || s.Token != "t" {
		t.Fatalf("got %+v", s)
	}
}

// Scenario "Adresse et jeton de sources différentes", the other way round: the token of the variable is used, so the
// mode of the file is not checked.
func TestAddressFromFileTokenFromVariable(t *testing.T) {
	d := configured(`{"endpoint": "http://127.0.0.1:8090", "token": "f"}`, 0o644)
	s, err := d.load(map[string]string{"SUSAN_TOKEN": "tok"})
	if err != nil {
		t.Fatalf("got %v, want no error: the token of the file is not used", err)
	}
	if s.Endpoint.URL("") != "http://127.0.0.1:8090" || s.Token != "tok" {
		t.Fatalf("got %+v", s)
	}
}

func TestAddressAndTokenFromAPrivateFile(t *testing.T) {
	s, err := configured(bothKeys, 0o600).load(nil)
	if err != nil {
		t.Fatal(err)
	}
	if s.Endpoint.URL("") != "http://127.0.0.1:8090" || s.Token != "t" {
		t.Fatalf("got %+v", s)
	}
}

// Scenario "Fichier lisible par tous": any right of the group or of other users on a file whose token is used.
func TestFileOpenToOthersIsInsecure(t *testing.T) {
	for _, mode := range []fs.FileMode{0o644, 0o620} {
		t.Run(mode.String(), func(t *testing.T) {
			_, err := configured(bothKeys, mode).load(nil)
			var insecure *ConfigInsecureError
			if !errors.As(err, &insecure) {
				t.Fatalf("got %v, want ConfigInsecureError", err)
			}
			if insecure.Path != configFile {
				t.Fatalf("path %q, want %q", insecure.Path, configFile)
			}
		})
	}
}

// Scenario "Fichier lisible par tous": the mode is checked before the address.
func TestModeIsCheckedBeforeTheAddress(t *testing.T) {
	_, err := configured(`{"endpoint": "http://example.test", "token": "t"}`, 0o644).load(nil)
	var insecure *ConfigInsecureError
	if !errors.As(err, &insecure) {
		t.Fatalf("got %v, want ConfigInsecureError", err)
	}
	var plain *domain.InsecureEndpointError
	if errors.As(err, &plain) {
		t.Fatalf("got %v, want no InsecureEndpointError", err)
	}
}

// Scenario "Fichier de configuration invalide".
func TestMalformedFile(t *testing.T) {
	_, err := configured(`{not json`, 0o600).load(nil)
	var bad *ConfigFileError
	if !errors.As(err, &bad) || bad.Path != configFile {
		t.Fatalf("got %v, want ConfigFileError on %s", err, configFile)
	}
}

// Scenario "Fichier de configuration invalide": a stat failure other than an absent file.
func TestStatFailureIsAnInvalidFile(t *testing.T) {
	boom := errors.New("permission denied")
	reads := 0
	_, err := LoadSettings(environ(nil), dir,
		func(string) ([]byte, error) { reads++; return nil, nil },
		func(string) (fs.FileInfo, error) { return nil, boom })
	var bad *ConfigFileError
	if !errors.As(err, &bad) || !errors.Is(err, boom) || bad.Path != configFile {
		t.Fatalf("got %v, want ConfigFileError on %s caused by %v", err, configFile, boom)
	}
	if reads != 0 {
		t.Fatalf("read called %d times after a failed stat", reads)
	}
}

// Scenario "Fichier de configuration invalide": a file that cannot be read.
func TestUnreadableFileIsAnInvalidFile(t *testing.T) {
	boom := errors.New("permission denied")
	d := configured(bothKeys, 0o600)
	_, err := LoadSettings(environ(nil), dir, func(string) ([]byte, error) { return nil, boom }, d.stat)
	var bad *ConfigFileError
	if !errors.As(err, &bad) || !errors.Is(err, boom) || bad.Path != configFile {
		t.Fatalf("got %v, want ConfigFileError on %s caused by %v", err, configFile, boom)
	}
}

// Scenario "Point d'accès en clair": the rule holds for an address of either source.
func TestInsecureEndpointFromEitherSource(t *testing.T) {
	_, err := (&disk{}).load(map[string]string{"SUSAN_ENDPOINT": "http://operator.example.test", "SUSAN_TOKEN": "tok"})
	var insecure *domain.InsecureEndpointError
	if !errors.As(err, &insecure) {
		t.Fatalf("env: got %v, want InsecureEndpointError", err)
	}
	_, err = configured(`{"endpoint": "http://operator.example.test", "token": "t"}`, 0o600).load(nil)
	if !errors.As(err, &insecure) {
		t.Fatalf("file: got %v, want InsecureEndpointError", err)
	}
}

// Scenario "Ancienne variable seule": FLOWCTL_ENDPOINT alone gives the same failure as no address at all, and no
// FLOWCTL_* variable is ever read.
func TestOldVariableAloneIsAMissingConfiguration(t *testing.T) {
	var read []string
	getenv := func(k string) string {
		read = append(read, k)
		return map[string]string{"FLOWCTL_ENDPOINT": "https://operator.example.test", "FLOWCTL_TOKEN": "tok"}[k]
	}
	d := &disk{}
	s, err := LoadSettings(getenv, dir, d.read, d.stat)
	var missing *ConfigMissingError
	if !errors.As(err, &missing) {
		t.Fatalf("got settings %+v and error %v, want ConfigMissingError", s, err)
	}
	for _, k := range read {
		if strings.HasPrefix(k, "FLOWCTL_") {
			t.Errorf("variable %s was read", k)
		}
	}
}

// Scenario "Ancien fichier de configuration": with no SUSAN_* variable and only flowctl/config.json on disk, that file
// is neither stat'ed nor read, and the configuration is missing.
func TestOldConfigurationFileIsNeverRead(t *testing.T) {
	d := &disk{files: map[string]file{
		filepath.Join(dir, "flowctl", "config.json"): {content: `{"endpoint":"https://operator.example.test","token":"tok"}`, mode: 0o600},
	}}
	s, err := d.load(nil)
	var missing *ConfigMissingError
	if !errors.As(err, &missing) {
		t.Fatalf("got settings %+v and error %v, want ConfigMissingError", s, err)
	}
	for _, p := range append(d.stats, d.reads...) {
		if strings.Contains(p, "flowctl") {
			t.Errorf("path %s was used", p)
		}
	}
}

// A configuration directory that cannot be found reads as an absent file: the variables alone still give a client.
func TestOpenWithoutConfigurationDirectory(t *testing.T) {
	noDir := func() (string, error) { return "", errors.New("neither $XDG_CONFIG_HOME nor $HOME is defined") }

	t.Setenv("SUSAN_ENDPOINT", "https://operator.example.test")
	t.Setenv("SUSAN_TOKEN", "tok")
	if dashboard, err := open(noDir); err != nil || dashboard == nil {
		t.Fatalf("with the variables: got %v, %v, want a client", dashboard, err)
	}

	t.Setenv("SUSAN_ENDPOINT", "")
	t.Setenv("SUSAN_TOKEN", "")
	_, err := open(noDir)
	var missing *ConfigMissingError
	if !errors.As(err, &missing) {
		t.Fatalf("without the variables: got %v, want ConfigMissingError", err)
	}
}
