package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"

	"github.com/gplanchat/susan/internal/susancli/domain"
)

// runner runs a program without a shell and returns its standard output; its error carries the standard error output.
type runner func(ctx context.Context, name string, args ...string) ([]byte, error)

// dockerToken reads the client token in the running dashboard container of the Compose project.
func dockerToken(ctx context.Context, run runner, project string) ([]byte, error) {
	ids, err := run(ctx, "docker", "ps", "-q",
		"--filter", "label=com.docker.compose.project="+project,
		"--filter", "label=com.docker.compose.service=dashboard",
		"--filter", "status=running",
	)
	if err != nil {
		if errors.Is(err, exec.ErrNotFound) {
			return nil, &SoloDockerMissingError{}
		}
		return nil, &SoloNotRunningError{Project: project, Err: err}
	}
	fields := bytes.Fields(ids)
	if len(fields) == 0 {
		return nil, &SoloNotRunningError{Project: project}
	}
	out, err := run(ctx, "docker", "exec", string(fields[0]), "cat", "/keys/client-token")
	if err != nil {
		return nil, &SoloNotRunningError{Project: project, Err: err}
	}
	token := bytes.TrimSpace(out)
	if len(token) == 0 {
		return nil, &SoloTokenMissingError{}
	}
	return token, nil
}

const soloHelp = `susan solo login [--endpoint URL] [--project NOM] [--output json]

Lit le jeton client dans le conteneur dashboard du projet Compose nommé (par défaut susan), puis remplace
susan/config.json par l'adresse (par défaut http://127.0.0.1:8090) et ce jeton. Aucune requête n'est envoyée.
`

// soloLogin runs susan solo login. It never calls Deps.Open: the configuration it writes is what Open reads.
func soloLogin(ctx context.Context, args []string, d Deps) error {
	if len(args) == 0 || args[0] != "login" {
		return &UsageError{Message: "Cette commande n'existe pas."}
	}
	fs := flag.NewFlagSet("solo login", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	output := fs.String("output", "text", "")
	raw := fs.String("endpoint", "http://127.0.0.1:8090", "")
	project := fs.String("project", "susan", "")
	rest, err := parseInterspersed(fs, args[1:])
	if err != nil {
		return err
	}
	if len(rest) != 0 {
		return &UsageError{Message: "Le nombre d'arguments est incorrect."}
	}
	if *output != "text" && *output != "json" {
		return &UsageError{Message: "L'option --output vaut text ou json."}
	}
	endpoint, err := domain.NewEndpoint(*raw)
	if err != nil {
		return err
	}
	dir, err := d.ConfigDir()
	if err != nil {
		return &ConfigFileError{Err: err} // no Path: the configuration directory itself is missing
	}
	token, err := d.SoloToken(ctx, *project)
	if err != nil {
		return err
	}
	path := filepath.Join(dir, "susan", "config.json")
	data, err := json.Marshal(struct {
		Endpoint string `json:"endpoint"`
		Token    string `json:"token"`
	}{endpoint.URL(""), string(bytes.TrimSpace(token))})
	if err != nil {
		return err
	}
	if err := writeAtomically(path, data); err != nil {
		return &ConfigFileError{Path: path, Err: err}
	}
	if *output == "json" {
		return json.NewEncoder(d.Stdout).Encode(map[string]map[string]string{
			"login": {"endpoint": endpoint.URL(""), "config": path},
		})
	}
	_, err = fmt.Fprintf(d.Stdout, "La configuration de %s est écrite dans %s.\n", endpoint.URL(""), path)
	return err
}

// writeAtomically replaces path by a temporary file renamed over it, so that no reader sees a half-written file.
func writeAtomically(path string, data []byte) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	if err := os.Chmod(dir, 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".config-*.json") // created in mode 0600
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name()) // a no-op once renamed
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}

// execRunner runs a program and returns its standard output; on failure, *exec.ExitError carries the standard error.
func execRunner(ctx context.Context, name string, args ...string) ([]byte, error) {
	return exec.CommandContext(ctx, name, args...).Output()
}
