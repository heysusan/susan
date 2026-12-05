// Package awfstore is the driven adapter that reads AWF's states folder, read-only.
//
// AWF writes one JSON file per run in that folder, by temporary file then rename, so a
// finished *.json file is never half written. This adapter is the anti-corruption layer:
// AWF's field names and statuses stop here.
package awfstore

import (
	"context"
	"encoding/json"
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/gplanchat/susan/internal/runs/domain"
)

type StoreUnreadableError struct {
	Dir   string
	Cause error
}

func (*StoreUnreadableError) Error() string   { return "The AWF states folder could not be read." }
func (e *StoreUnreadableError) Unwrap() error { return e.Cause }

type fileKey struct {
	modTime time.Time
	size    int64
}

type cached struct {
	key      fileKey
	snapshot domain.Snapshot
}

type Store struct {
	dir string
	log *slog.Logger

	mu    sync.Mutex
	cache map[string]cached
}

func New(dir string, log *slog.Logger) *Store {
	return &Store{dir: dir, log: log, cache: map[string]cached{}}
}

// Snapshots lists every run in the folder. A file that cannot be read is logged and skipped,
// so one damaged file does not hide the other runs.
func (s *Store) Snapshots(ctx context.Context) ([]domain.Snapshot, error) {
	entries, err := os.ReadDir(s.dir)
	if err != nil {
		return nil, &StoreUnreadableError{Dir: s.dir, Cause: err}
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	next := make(map[string]cached, len(entries))
	out := make([]domain.Snapshot, 0, len(entries))
	for _, e := range entries {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		info, err := e.Info()
		if err != nil {
			s.log.Warn("AWF state file skipped", "file", e.Name(), "error", err)
			continue
		}
		key := fileKey{modTime: info.ModTime(), size: info.Size()}
		if c, ok := s.cache[e.Name()]; ok && c.key == key {
			next[e.Name()] = c
			out = append(out, c.snapshot)
			continue
		}
		snap, err := s.read(filepath.Join(s.dir, e.Name()))
		if err != nil {
			s.log.Warn("AWF state file skipped", "file", e.Name(), "error", err)
			continue
		}
		next[e.Name()] = cached{key: key, snapshot: snap}
		out = append(out, snap)
	}
	s.cache = next
	return out, nil
}

// file mirrors the part of AWF's state file the dashboard needs.
type file struct {
	WorkflowID   string
	WorkflowName string
	Status       string
	CurrentStep  string
	States       map[string]stepFile
	StartedAt    time.Time
	CompletedAt  time.Time
}

type stepFile struct {
	Name        string
	Status      string
	StartedAt   time.Time
	CompletedAt time.Time
}

func (s *Store) read(path string) (domain.Snapshot, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return domain.Snapshot{}, err
	}
	var f file
	if err := json.Unmarshal(raw, &f); err != nil {
		return domain.Snapshot{}, err
	}
	return translate(f), nil
}

func translate(f file) domain.Snapshot {
	steps := make([]domain.Step, 0, len(f.States)+1)
	for name, st := range f.States {
		if st.Name != "" {
			name = st.Name
		}
		steps = append(steps, domain.Step{Name: name, Status: domain.StepStatus(st.Status), StartedAt: st.StartedAt, FinishedAt: st.CompletedAt})
	}
	// AWF keeps steps in a map: execution order is the order they started.
	sort.Slice(steps, func(i, j int) bool {
		if !steps[i].StartedAt.Equal(steps[j].StartedAt) {
			return steps[i].StartedAt.Before(steps[j].StartedAt)
		}
		return steps[i].Name < steps[j].Name
	})

	// AWF records a step when it finishes: the one in progress is only named by CurrentStep.
	// ponytail: its start is taken as the end of the previous step; AWF does not record it.
	if f.Status == string(domain.RunRunning) && f.CurrentStep != "" {
		if _, recorded := f.States[f.CurrentStep]; !recorded {
			start := f.StartedAt
			if n := len(steps); n > 0 {
				start = steps[n-1].FinishedAt
			}
			steps = append(steps, domain.Step{Name: f.CurrentStep, Status: domain.StepRunning, StartedAt: start})
		}
	}

	return domain.Snapshot{
		ID:         domain.RunID(f.WorkflowID),
		Workflow:   f.WorkflowName,
		Status:     domain.RunStatus(f.Status),
		StartedAt:  f.StartedAt,
		FinishedAt: f.CompletedAt,
		Steps:      steps,
	}
}
