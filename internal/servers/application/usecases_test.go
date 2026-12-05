package application_test

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gplanchat/susan/internal/servers/application"
	"github.com/gplanchat/susan/internal/servers/domain"
)

var at = time.Date(2026, 10, 27, 9, 0, 0, 0, time.UTC)

func now() time.Time { return at }

type fakeRegistry struct {
	mu      sync.Mutex
	servers []domain.Server
	failOn  string
}

func (r *fakeRegistry) List(context.Context) ([]domain.Server, error) {
	if r.failOn == "list" {
		return nil, errors.New("disk")
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]domain.Server(nil), r.servers...), nil
}

func (r *fakeRegistry) Add(_ context.Context, s domain.Server) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, other := range r.servers {
		if domain.SameName(other.Name(), s.Name()) {
			return &application.NameTakenError{Name: s.Name()}
		}
		if other.Address() == s.Address() {
			return &application.AddressTakenError{Address: s.Address()}
		}
	}
	r.servers = append(r.servers, s)
	return nil
}

func (r *fakeRegistry) Remove(_ context.Context, id domain.ServerID) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	for i, s := range r.servers {
		if s.ID() == id {
			r.servers = append(r.servers[:i], r.servers[i+1:]...)
			return nil
		}
	}
	return &application.ServerNotFoundError{ID: id}
}

type fakeProber struct {
	byAddress map[string]application.Probe
	inflight  atomic.Int32
	peak      atomic.Int32
	delay     time.Duration
}

func (p *fakeProber) Probe(_ context.Context, a domain.Address) application.Probe {
	n := p.inflight.Add(1)
	for {
		peak := p.peak.Load()
		if n <= peak || p.peak.CompareAndSwap(peak, n) {
			break
		}
	}
	time.Sleep(p.delay)
	p.inflight.Add(-1)
	return p.byAddress[a.String()]
}

func ids() application.NewID {
	var n atomic.Int32
	return func() domain.ServerID { return domain.ServerID("s" + string(rune('0'+n.Add(1)))) }
}

func TestRegisterThenListKeepsTheOrderAndChecksEachServer(t *testing.T) {
	registry := &fakeRegistry{}
	register := application.NewRegisterServer(registry, ids(), now)
	for _, c := range [][2]string{{"park", "http://a:2511"}, {"shop", "http://b:2511"}} {
		if _, err := register.Execute(context.Background(), c[0], c[1]); err != nil {
			t.Fatal(err)
		}
	}
	prober := &fakeProber{byAddress: map[string]application.Probe{
		"http://a:2511": {Reachable: true},
		"http://b:2511": {Reason: application.ReasonRefused},
	}}
	got, err := application.NewListServers(registry, prober, now).Execute(context.Background())
	if err != nil || len(got) != 2 {
		t.Fatalf("got %v, err %v", got, err)
	}
	if got[0].Server.Name() != "park" || !got[0].Probe.Reachable || got[1].Server.Name() != "shop" || got[1].Probe.Reason != application.ReasonRefused {
		t.Fatalf("statuses = %+v", got)
	}
	if !got[0].CheckedAt.Equal(at) {
		t.Fatalf("checked at %v", got[0].CheckedAt)
	}
}

func TestListChecksTheServersAtTheSameTime(t *testing.T) {
	registry := &fakeRegistry{}
	register := application.NewRegisterServer(registry, ids(), now)
	prober := &fakeProber{byAddress: map[string]application.Probe{}, delay: 50 * time.Millisecond}
	for _, c := range [][2]string{{"a", "http://a"}, {"b", "http://b"}, {"c", "http://c"}} {
		if _, err := register.Execute(context.Background(), c[0], c[1]); err != nil {
			t.Fatal(err)
		}
	}
	start := time.Now()
	if _, err := application.NewListServers(registry, prober, now).Execute(context.Background()); err != nil {
		t.Fatal(err)
	}
	if elapsed := time.Since(start); elapsed >= 140*time.Millisecond || prober.peak.Load() < 2 {
		t.Fatalf("the checks ran one after the other: %v, peak %d", elapsed, prober.peak.Load())
	}
}

func TestRegisterRefusesWhatIsNotValidWithoutTouchingTheRegistry(t *testing.T) {
	registry := &fakeRegistry{}
	register := application.NewRegisterServer(registry, ids(), now)
	var name *domain.InvalidNameError
	if _, err := register.Execute(context.Background(), " ", "http://a"); !errors.As(err, &name) {
		t.Fatalf("err = %v", err)
	}
	var address *domain.InvalidAddressError
	if _, err := register.Execute(context.Background(), "park", "ftp://a"); !errors.As(err, &address) {
		t.Fatalf("err = %v", err)
	}
	if list, _ := registry.List(context.Background()); len(list) != 0 {
		t.Fatalf("registry = %v", list)
	}
}

func TestRegisterRefusesANameOrAddressAlreadyTaken(t *testing.T) {
	registry := &fakeRegistry{}
	register := application.NewRegisterServer(registry, ids(), now)
	if _, err := register.Execute(context.Background(), "Park", "http://a:2511"); err != nil {
		t.Fatal(err)
	}
	var name *application.NameTakenError
	if _, err := register.Execute(context.Background(), "park", "http://other"); !errors.As(err, &name) || name.Name != "park" {
		t.Fatalf("err = %v", err)
	}
	var address *application.AddressTakenError
	if _, err := register.Execute(context.Background(), "other", "http://A:2511/"); !errors.As(err, &address) || address.Address.String() != "http://a:2511" {
		t.Fatalf("err = %v", err)
	}
}

func TestRemoveTakesTheServerOutAndTellsWhenItIsUnknown(t *testing.T) {
	registry := &fakeRegistry{}
	server, _ := application.NewRegisterServer(registry, ids(), now).Execute(context.Background(), "park", "http://a")
	remove := application.NewRemoveServer(registry)
	if err := remove.Execute(context.Background(), server.ID()); err != nil {
		t.Fatal(err)
	}
	var missing *application.ServerNotFoundError
	if err := remove.Execute(context.Background(), server.ID()); !errors.As(err, &missing) || missing.ID != server.ID() {
		t.Fatalf("err = %v", err)
	}
}

func TestListReportsAnUnreadableRegistryWithItsCause(t *testing.T) {
	_, err := application.NewListServers(&fakeRegistry{failOn: "list"}, &fakeProber{}, now).Execute(context.Background())
	var unavailable *application.RegistryUnavailableError
	if !errors.As(err, &unavailable) || unavailable.Cause == nil {
		t.Fatalf("err = %v", err)
	}
}
