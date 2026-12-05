package memory_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/gplanchat/susan/internal/servers/application"
	"github.com/gplanchat/susan/internal/servers/domain"
	"github.com/gplanchat/susan/internal/servers/infrastructure/memory"
)

func server(id, name, address string) domain.Server {
	n, _ := domain.NewName(name)
	a, _ := domain.NewAddress(address)
	return domain.NewServer(domain.ServerID(id), n, a, time.Time{})
}

func TestTheMemoryRegistryAppliesTheSameRulesAsTheFile(t *testing.T) {
	r := memory.NewRegistry()
	ctx := context.Background()
	if err := r.Add(ctx, server("1", "Park", "http://a")); err != nil {
		t.Fatal(err)
	}
	var name *application.NameTakenError
	if err := r.Add(ctx, server("2", "park", "http://b")); !errors.As(err, &name) {
		t.Fatalf("err = %v", err)
	}
	var address *application.AddressTakenError
	if err := r.Add(ctx, server("2", "shop", "http://a")); !errors.As(err, &address) {
		t.Fatalf("err = %v", err)
	}
	if err := r.Remove(ctx, "1"); err != nil {
		t.Fatal(err)
	}
	var missing *application.ServerNotFoundError
	if err := r.Remove(ctx, "1"); !errors.As(err, &missing) {
		t.Fatalf("err = %v", err)
	}
	if list, _ := r.List(ctx); len(list) != 0 {
		t.Fatalf("list = %v", list)
	}
}
