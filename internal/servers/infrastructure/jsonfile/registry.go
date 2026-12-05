// Package jsonfile is the driven adapter that keeps the registered servers in a JSON file.
// The file is written whole, to a temporary file renamed over the old one, so that a reader never sees a half-written list.
// A missing file is an empty list.
package jsonfile

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/gplanchat/susan/internal/servers/application"
	"github.com/gplanchat/susan/internal/servers/domain"
)

// UnreadableFileError means the file exists but cannot be read, or cannot be written.
type UnreadableFileError struct {
	Path  string
	Cause error
}

func (*UnreadableFileError) Error() string   { return "The servers file cannot be read or written." }
func (e *UnreadableFileError) Unwrap() error { return e.Cause }

// CorruptFileError means the file is not a list of valid servers. It is never overwritten: the operator fixes or removes it.
type CorruptFileError struct {
	Path  string
	Cause error
}

func (*CorruptFileError) Error() string {
	return "The servers file does not hold a valid list of servers."
}
func (e *CorruptFileError) Unwrap() error { return e.Cause }

type record struct {
	ID           string    `json:"id"`
	Name         string    `json:"name"`
	URL          string    `json:"url"`
	RegisteredAt time.Time `json:"registeredAt"`
}

type document struct {
	Servers []record `json:"servers"`
}

type Registry struct {
	path string
	mu   sync.Mutex
}

func New(path string) *Registry { return &Registry{path: path} }

func (r *Registry) List(context.Context) ([]domain.Server, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.load()
}

func (r *Registry) Add(_ context.Context, server domain.Server) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	servers, err := r.load()
	if err != nil {
		return err
	}
	if err := application.EnsureAvailable(servers, server); err != nil {
		return err
	}
	return r.save(append(servers, server))
}

func (r *Registry) Remove(_ context.Context, id domain.ServerID) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	servers, err := r.load()
	if err != nil {
		return err
	}
	rest, err := application.Without(servers, id)
	if err != nil {
		return err
	}
	return r.save(rest)
}

func (r *Registry) load() ([]domain.Server, error) {
	raw, err := os.ReadFile(r.path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, &UnreadableFileError{Path: r.path, Cause: err}
	}
	var doc document
	if err := json.Unmarshal(raw, &doc); err != nil {
		return nil, &CorruptFileError{Path: r.path, Cause: err}
	}
	servers := make([]domain.Server, 0, len(doc.Servers))
	for _, rec := range doc.Servers {
		name, err := domain.NewName(rec.Name)
		if err != nil {
			return nil, &CorruptFileError{Path: r.path, Cause: err}
		}
		address, err := domain.NewAddress(rec.URL)
		if err != nil {
			return nil, &CorruptFileError{Path: r.path, Cause: err}
		}
		servers = append(servers, domain.NewServer(domain.ServerID(rec.ID), name, address, rec.RegisteredAt))
	}
	return servers, nil
}

func (r *Registry) save(servers []domain.Server) error {
	doc := document{Servers: make([]record, 0, len(servers))}
	for _, s := range servers {
		doc.Servers = append(doc.Servers, record{ID: string(s.ID()), Name: string(s.Name()), URL: s.Address().String(), RegisteredAt: s.RegisteredAt()})
	}
	raw, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return &UnreadableFileError{Path: r.path, Cause: err}
	}
	if err := writeAtomically(r.path, append(raw, '\n')); err != nil {
		return &UnreadableFileError{Path: r.path, Cause: err}
	}
	return nil
}

// writeAtomically writes to a temporary file in the same folder, then renames it over the target.
func writeAtomically(path string, data []byte) (err error) {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".servers-*.json")
	if err != nil {
		return err
	}
	defer func() {
		if err != nil {
			err = errors.Join(err, tmp.Close(), os.Remove(tmp.Name()))
		}
	}()
	if _, err = tmp.Write(data); err != nil {
		return err
	}
	if err = tmp.Sync(); err != nil {
		return err
	}
	if err = tmp.Close(); err != nil {
		return err
	}
	if err = os.Chmod(tmp.Name(), 0o600); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}
