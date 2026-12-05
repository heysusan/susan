package domain_test

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/gplanchat/susan/internal/servers/domain"
)

func TestNameIsTrimmedAndKept(t *testing.T) {
	name, err := domain.NewName("  park  ")
	if err != nil || name != "park" {
		t.Fatalf("name %q, err %v", name, err)
	}
}

func TestNameProblems(t *testing.T) {
	cases := map[string]struct {
		raw  string
		want domain.NameProblem
	}{
		"empty":        {"", domain.NameEmpty},
		"only spaces":  {"   ", domain.NameEmpty},
		"too long":     {strings.Repeat("é", 65), domain.NameTooLong},
		"control char": {"pa\nrk", domain.NameHasControlCharacters},
	}
	for label, c := range cases {
		_, err := domain.NewName(c.raw)
		var invalid *domain.InvalidNameError
		if !errors.As(err, &invalid) || invalid.Problem != c.want {
			t.Errorf("%s: err %v, want problem %s", label, err, c.want)
		}
	}
	if _, err := domain.NewName(strings.Repeat("é", 64)); err != nil {
		t.Errorf("64 characters must be accepted, counted as characters and not bytes: %v", err)
	}
}

func TestAddressIsNormalized(t *testing.T) {
	cases := map[string]string{
		"http://127.0.0.1:2511":        "http://127.0.0.1:2511",
		"http://127.0.0.1:2511/":       "http://127.0.0.1:2511",
		"  HTTPS://Awf.Example.COM/  ": "https://awf.example.com",
		"http://host/prefix//":         "http://host/prefix",
	}
	for raw, want := range cases {
		got, err := domain.NewAddress(raw)
		if err != nil || got.String() != want {
			t.Errorf("%q: got %q, err %v, want %q", raw, got, err, want)
		}
	}
}

func TestAddressProblems(t *testing.T) {
	cases := map[string]domain.AddressProblem{
		"":                         domain.AddressEmpty,
		"127.0.0.1:2511":           domain.AddressNotAbsolute,
		"localhost":                domain.AddressNotAbsolute,
		"http://":                  domain.AddressNotAbsolute,
		"ftp://host":               domain.AddressScheme,
		"file:///etc/passwd":       domain.AddressNotAbsolute,
		"http://user:pw@host:2511": domain.AddressCredentials,
		"http://host/?token=x":     domain.AddressQueryOrFragment,
		"http://host/#top":         domain.AddressQueryOrFragment,
	}
	for raw, want := range cases {
		_, err := domain.NewAddress(raw)
		var invalid *domain.InvalidAddressError
		if !errors.As(err, &invalid) || invalid.Problem != want {
			t.Errorf("%q: err %v, want problem %s", raw, err, want)
		}
	}
}

func TestServerKeepsWhatItWasGiven(t *testing.T) {
	at := time.Date(2026, 10, 27, 9, 0, 0, 0, time.UTC)
	name, _ := domain.NewName("park")
	address, _ := domain.NewAddress("http://localhost:2511")
	s := domain.NewServer("s1", name, address, at)
	if s.ID() != "s1" || s.Name() != "park" || s.Address().String() != "http://localhost:2511" || !s.RegisteredAt().Equal(at) {
		t.Fatalf("server = %+v", s)
	}
}

func TestSameNameIgnoresCase(t *testing.T) {
	if !domain.SameName("Park", "park") || domain.SameName("park", "parks") {
		t.Fatal("names are compared as labels, ignoring case")
	}
}
