package main

import (
	"bytes"
	"errors"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
)

const (
	askLine     = "ask: nexus-agent ask\n"
	excludeLine = "/.awf/commands.yaml"
)

// CommandsFileError reports that the commands file or its exclude line could not be read or written.
type CommandsFileError struct {
	Path string
	Err  error
}

func (e *CommandsFileError) Error() string { return "cannot declare the ask command in the clone" }
func (e *CommandsFileError) Unwrap() error { return e.Err }

// declareAsk declares the ask command of pack openspec-tdd in the clone at workdir (design D3).
func declareAsk(workdir string, log *slog.Logger) error {
	path := filepath.Join(workdir, ".awf", "commands.yaml")
	own, err := os.ReadFile(path)
	switch {
	case err == nil:
		if !hasAskLine(own) {
			log.Warn("the clone declares its own commands file without ask: the questions of the pack are not filed", "path", path)
		}
		return nil
	case !errors.Is(err, fs.ErrNotExist):
		return &CommandsFileError{Path: path, Err: err}
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return &CommandsFileError{Path: path, Err: err}
	}
	if err := os.WriteFile(path, []byte(askLine), 0o644); err != nil {
		return &CommandsFileError{Path: path, Err: err}
	}
	return excludeCommandsFile(filepath.Join(workdir, ".git", "info", "exclude"))
}

func hasAskLine(content []byte) bool {
	for _, line := range strings.Split(string(content), "\n") {
		if strings.HasPrefix(strings.TrimSpace(line), "ask:") {
			return true
		}
	}
	return false
}

// excludeCommandsFile appends the exclude line once, so git status and the scope gates do not see the file.
func excludeCommandsFile(path string) error {
	current, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return &CommandsFileError{Path: path, Err: err}
	}
	for _, line := range strings.Split(string(current), "\n") {
		if strings.TrimSpace(line) == excludeLine {
			return nil
		}
	}
	if len(current) > 0 && !bytes.HasSuffix(current, []byte("\n")) {
		current = append(current, '\n')
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return &CommandsFileError{Path: path, Err: err}
	}
	if err := os.WriteFile(path, append(current, excludeLine+"\n"...), 0o644); err != nil {
		return &CommandsFileError{Path: path, Err: err}
	}
	return nil
}

// declareAskOf declares the ask command in the clone of the run, before awf starts; a run without a working copy has no
// clone to declare it in.
func declareAskOf(log *slog.Logger, s Settings) error {
	if s.WorkDir == "" {
		return nil
	}
	return declareAsk(s.WorkDir, log)
}
