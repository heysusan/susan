package main

import (
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// WaiverRegistryError reports that the waiver registry of the clone could not be located or written.
type WaiverRegistryError struct {
	Path string
	Err  error
}

func (e *WaiverRegistryError) Error() string { return "cannot write the waiver registry in the clone" }
func (e *WaiverRegistryError) Unwrap() error { return e.Err }

// writeWaiverRegistry writes content to awf/waivers.yaml under the git common directory of workdir, replacing it.
func writeWaiverRegistry(workdir, content string) error {
	out, err := exec.Command("git", "-C", workdir, "rev-parse", "--git-common-dir").Output()
	if err != nil {
		return &WaiverRegistryError{Path: workdir, Err: err}
	}
	dir := strings.TrimSpace(string(out))
	if !filepath.IsAbs(dir) { // git prints it relative to workdir
		dir = filepath.Join(workdir, dir)
	}
	dir = filepath.Join(dir, "awf")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return &WaiverRegistryError{Path: dir, Err: err}
	}
	path := filepath.Join(dir, "waivers.yaml")
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		return &WaiverRegistryError{Path: path, Err: err}
	}
	return nil
}

// writeWaivers writes the waivers of the run before awf starts; without a working copy it logs that they are not
// written.
func writeWaivers(log *slog.Logger, s Settings) error {
	if s.Waivers == "" {
		return nil
	}
	if s.WorkDir == "" {
		log.Warn("waivers not written: the run has no working copy")
		return nil
	}
	return writeWaiverRegistry(s.WorkDir, s.Waivers)
}
