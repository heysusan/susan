package main

import (
	"encoding/json"
	"errors"
	"io/fs"
	"path/filepath"

	"github.com/gplanchat/susan/internal/susancli/domain"
)

// Settings is what every command needs to reach the operator.
type Settings struct {
	Endpoint domain.Endpoint
	Token    string
}

// LoadSettings reads the address from SUSAN_ENDPOINT and the token from SUSAN_TOKEN. When one of them is missing, the
// matching key of susan/config.json in configDir gives it. A token taken from that file requires a file that neither
// the group nor other users have a right on.
func LoadSettings(getenv func(string) string, configDir string, read func(string) ([]byte, error),
	stat func(string) (fs.FileInfo, error)) (Settings, error) {
	raw, token := getenv("SUSAN_ENDPOINT"), getenv("SUSAN_TOKEN")
	if raw == "" || token == "" {
		path := filepath.Join(configDir, "susan", "config.json")
		info, err := stat(path)
		switch {
		case errors.Is(err, fs.ErrNotExist):
			return Settings{}, &ConfigMissingError{}
		case err != nil:
			return Settings{}, &ConfigFileError{Path: path, Err: err}
		}
		data, err := read(path)
		if err != nil {
			return Settings{}, &ConfigFileError{Path: path, Err: err}
		}
		var file struct {
			Endpoint string `json:"endpoint"`
			Token    string `json:"token"`
		}
		if err := json.Unmarshal(data, &file); err != nil {
			return Settings{}, &ConfigFileError{Path: path, Err: err}
		}
		if raw == "" {
			raw = file.Endpoint
		}
		if token == "" && file.Token != "" {
			if info.Mode().Perm()&0o077 != 0 {
				return Settings{}, &ConfigInsecureError{Path: path}
			}
			token = file.Token
		}
	}
	if raw == "" || token == "" {
		return Settings{}, &ConfigMissingError{}
	}
	endpoint, err := domain.NewEndpoint(raw)
	if err != nil {
		return Settings{}, err
	}
	return Settings{Endpoint: endpoint, Token: token}, nil
}
