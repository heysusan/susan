package controlplane_test

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"net"
	"sync"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/test/bufconn"

	"github.com/gplanchat/susan/internal/agentproto/contracttest"
	agentv1 "github.com/gplanchat/susan/internal/agentproto/nexus/agent/v1"
	"github.com/gplanchat/susan/internal/operator/application"
	"github.com/gplanchat/susan/internal/operator/domain"
	"github.com/gplanchat/susan/internal/operator/infrastructure/controlplane"
)

// The contract of the run protocol, against the real server, the real application and the real domain of the operator.
// Only the registry and the neighbours of the operator are in memory.

// snapshots keeps the runs as a registry does: what comes back is rebuilt from what was written.
type snapshots struct {
	mu   sync.Mutex
	runs map[domain.RunID]domain.Snapshot
}

func (s *snapshots) Find(_ context.Context, id domain.RunID) (*domain.Run, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	snap, ok := s.runs[id]
	if !ok {
		return nil, false, nil
	}
	run, err := domain.Restore(snap)
	return run, err == nil, err
}

func (s *snapshots) Save(_ context.Context, run *domain.Run) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.runs[run.ID()] = run.Snapshot()
	return nil
}

func (s *snapshots) all(keep func(domain.State) bool) ([]*domain.Run, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []*domain.Run
	for _, snap := range s.runs {
		if !keep(snap.State) {
			continue
		}
		run, err := domain.Restore(snap)
		if err != nil {
			return nil, err
		}
		out = append(out, run)
	}
	return out, nil
}

func (s *snapshots) Open(context.Context) ([]*domain.Run, error) {
	return s.all(func(st domain.State) bool { return !st.IsTerminal() })
}
func (s *snapshots) All(context.Context) ([]*domain.Run, error) {
	return s.all(func(domain.State) bool { return true })
}
func (s *snapshots) OfProject(ctx context.Context, project domain.ProjectID) ([]*domain.Run, error) {
	all, err := s.All(ctx)
	var out []*domain.Run
	for _, run := range all {
		if run.Project() == project {
			out = append(out, run)
		}
	}
	return out, err
}

type anyProject struct{}

func (anyProject) Known(context.Context, domain.ProjectID) (bool, error) { return true, nil }

type noWorkload struct{}

func (noWorkload) Start(context.Context, application.StartSpec) error { return nil }
func (noWorkload) Stop(context.Context, domain.RunID) error           { return nil }
func (noWorkload) CatchUp(context.Context, domain.ProjectID, domain.RunID) error {
	return nil
}
func (noWorkload) Journals(context.Context) ([]application.Journal, error) {
	return nil, nil
}
func (noWorkload) Discard(context.Context, domain.ProjectID, domain.RunID) error {
	return nil
}

type noVault struct{}

func (noVault) Put(context.Context, domain.ProjectID, domain.RunID, domain.Inputs) error { return nil }
func (noVault) Get(context.Context, domain.ProjectID, domain.RunID) (domain.Inputs, error) {
	return domain.Inputs{}, nil
}
func (noVault) Delete(context.Context, domain.ProjectID, domain.RunID) error { return nil }

type noUsage struct{}

func (noUsage) Append(context.Context, domain.Consumption) error  { return nil }
func (noUsage) All(context.Context) ([]domain.Consumption, error) { return nil, nil }
func (noUsage) Between(context.Context, domain.ProjectID, []domain.RunID, time.Time, time.Time) ([]domain.Consumption, error) {
	return nil, nil
}

type countIDs struct{ n int }

func (c *countIDs) New() domain.RunID { c.n++; return domain.RunID(fmt.Sprintf("run-%d", c.n)) }

type takeRequests struct{}

func (takeRequests) Deposit(context.Context, domain.ProjectID, domain.RunID, application.Request) error {
	return nil
}

type takeReports struct{}

func (takeReports) Report(context.Context, domain.ProjectID, domain.RunID, application.UsageReport) error {
	return nil
}

type stateStore struct {
	mu      sync.Mutex
	content []byte
}

func (s *stateStore) Put(_ context.Context, _ domain.ProjectID, _ domain.RunID, file application.StateFile) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.content = file.Content
	return nil
}

func (s *stateStore) Get(_ context.Context, _ domain.ProjectID, id domain.RunID) ([]byte, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.content == nil {
		return nil, &application.StateFileNotFoundError{Run: id}
	}
	return s.content, nil
}

func (s *stateStore) get() []byte {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.content
}

func (s *stateStore) set(content []byte) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.content = content
}

// watched is the operator behind the server. It notes each sequence number the operator took as new: a message that stands
// for a burst of step events counts for every number of the burst.
type watched struct {
	op      *application.Operator
	mu      sync.Mutex
	applied []contracttest.Applied
	last    map[domain.Emitter]uint64 // last number noted per emitter
}

var wire = map[domain.Emitter]agentv1.Emitter{
	domain.EmitterAgent: agentv1.Emitter_EMITTER_AGENT, domain.EmitterPlugin: agentv1.Emitter_EMITTER_PLUGIN, domain.EmitterCollector: agentv1.Emitter_EMITTER_COLLECTOR,
}

func (w *watched) Receive(ctx context.Context, id domain.RunID, msg application.AgentMessage) (application.Receipt, error) {
	receipt, err := w.op.Receive(ctx, id, msg)
	if err == nil && msg.Seq > 0 && receipt.Verdict == domain.Fresh {
		// A burst may start with numbers the operator already held (a replay merged with what follows): only the new ones count.
		w.mu.Lock()
		if w.last == nil {
			w.last = map[domain.Emitter]uint64{}
		}
		for seq := w.last[msg.Emitter] + 1; seq <= msg.Seq; seq++ {
			w.applied = append(w.applied, contracttest.Applied{Emitter: wire[msg.Emitter], Seq: seq})
		}
		w.last[msg.Emitter] = msg.Seq
		w.mu.Unlock()
	}
	return receipt, err
}

func (w *watched) StateFile(ctx context.Context, id domain.RunID) ([]byte, error) {
	return w.op.StateFile(ctx, id)
}

type everyone struct{}

func (everyone) Authenticate(context.Context, domain.RunID, string) error { return nil }

func operatorUnderTest(t *testing.T) contracttest.Server {
	t.Helper()
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	runs, states, w := &snapshots{runs: map[domain.RunID]domain.Snapshot{}}, &stateStore{}, &watched{}
	server := controlplane.NewServer(w, everyone{}, log)
	w.op = application.New(application.Config{Limits: domain.Limits{Global: 4, DefaultPerProject: 4}, Logger: log}, application.Deps{
		Runs: runs, Projects: anyProject{}, Executor: noWorkload{}, Vault: noVault{}, Usage: noUsage{}, Channel: server,
		Requests: takeRequests{}, States: states, Reports: takeReports{}, IDs: &countIDs{}, Clock: time.Now,
	})
	// The run resumes a suspended one, so that it may ask for the state file to restore.
	view, err := w.op.Request(context.Background(), application.RequestRun{Project: "p", Workflow: "w", Resume: &domain.Resume{Predecessor: "run-0", From: "use"}})
	if err != nil {
		t.Fatal(err)
	}
	id := view.Run.ID()

	listener := bufconn.Listen(1 << 20)
	grpcServer := grpc.NewServer()
	agentv1.RegisterControlPlaneServer(grpcServer, server)
	go func() { _ = grpcServer.Serve(listener) }()
	conn, err := grpc.NewClient("passthrough:///operator",
		grpc.WithContextDialer(func(context.Context, string) (net.Conn, error) { return listener.Dial() }),
		grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close(); grpcServer.Stop() })

	return contracttest.Server{
		Client: agentv1.NewControlPlaneClient(conn), RunID: string(id), Token: "token",
		Cancel: func() {
			if _, err := w.op.Cancel(context.Background(), id); err != nil {
				t.Errorf("cancel: %v", err)
			}
		},
		SeedStateFile:   states.set,
		StoredStateFile: states.get,
		Applied: func() []contracttest.Applied {
			w.mu.Lock()
			defer w.mu.Unlock()
			return append([]contracttest.Applied(nil), w.applied...)
		},
		Lost: func() []contracttest.LostRange {
			run, ok, err := runs.Find(context.Background(), id)
			if err != nil || !ok {
				t.Errorf("run %s: %v", id, err)
				return nil
			}
			var out []contracttest.LostRange
			for _, l := range run.Losses() {
				out = append(out, contracttest.LostRange{Emitter: wire[l.Emitter], First: l.First, Last: l.Last})
			}
			return out
		},
	}
}

func TestTheOperatorHonoursTheContractOfTheRunProtocol(t *testing.T) {
	for _, c := range contracttest.Cases() {
		t.Run(c.Name, func(t *testing.T) { c.Run(t, operatorUnderTest(t)) })
	}
}
