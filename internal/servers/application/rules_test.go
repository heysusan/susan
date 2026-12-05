package application_test

import (
	"errors"
	"testing"

	"github.com/gplanchat/susan/internal/servers/application"
	"github.com/gplanchat/susan/internal/servers/domain"
)

func server(id, name, address string) domain.Server {
	n, _ := domain.NewName(name)
	a, _ := domain.NewAddress(address)
	return domain.NewServer(domain.ServerID(id), n, a, at)
}

func TestEnsureAvailableRefusesASameNameIgnoringCaseAndASameAddress(t *testing.T) {
	existing := []domain.Server{server("1", "Park", "http://a:2511")}
	var name *application.NameTakenError
	if err := application.EnsureAvailable(existing, server("2", "park", "http://b")); !errors.As(err, &name) {
		t.Fatalf("err = %v", err)
	}
	var address *application.AddressTakenError
	if err := application.EnsureAvailable(existing, server("2", "shop", "http://A:2511/")); !errors.As(err, &address) {
		t.Fatalf("err = %v", err)
	}
	if err := application.EnsureAvailable(existing, server("2", "shop", "http://b")); err != nil {
		t.Fatal(err)
	}
}

func TestWithoutKeepsTheOrderAndDoesNotTouchItsInput(t *testing.T) {
	existing := []domain.Server{server("1", "a", "http://a"), server("2", "b", "http://b"), server("3", "c", "http://c")}
	got, err := application.Without(existing, "2")
	if err != nil || len(got) != 2 || got[0].ID() != "1" || got[1].ID() != "3" {
		t.Fatalf("got %v, err %v", got, err)
	}
	if len(existing) != 3 || existing[1].ID() != "2" {
		t.Fatalf("the input changed: %v", existing)
	}
	var missing *application.ServerNotFoundError
	if _, err := application.Without(existing, "9"); !errors.As(err, &missing) || missing.ID != "9" {
		t.Fatalf("err = %v", err)
	}
}
