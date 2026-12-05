package main

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gplanchat/susan/internal/projects/application"
)

// listingForge is the fake forge of the tests that also lists the repositories of the forge.
type listingForge struct{ noForge }

func (listingForge) Repositories(context.Context) ([]application.ForgeRepository, error) {
	return []application.ForgeRepository{{Owner: "acme", Name: "api", FullName: "acme/api", Private: true, DefaultBranch: "main"}}, nil
}

func repositoriesOf(t *testing.T, forge application.Forge) string {
	t.Helper()
	cfg, err := parse(env(map[string]string{
		"NEXUS_DASHBOARD_DB": filepath.Join(t.TempDir(), "db.sqlite"), "NEXUS_OPERATOR_URL": "http://127.0.0.1:1",
	}), func(name string) ([]byte, error) {
		if name == "token-key" {
			return []byte(strings.Repeat("k", 32)), nil
		}
		return []byte("secret"), nil
	})
	if err != nil {
		t.Fatal(err)
	}
	a, err := build(cfg, forge, slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { a.db.Close() })
	_ = a.sync.RefreshAll(context.Background()) // the operator does not answer: only the list of the repositories is read
	srv := httptest.NewServer(a.handler)
	t.Cleanup(srv.Close)
	resp, err := http.Get(srv.URL + "/api/repositories")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != 200 {
		t.Fatalf("GET /api/repositories: %d %s", resp.StatusCode, body)
	}
	return string(body)
}

func TestRepositoriesWired(t *testing.T) {
	t.Run("a forge that lists its repositories fills GET /api/repositories at each refresh", func(t *testing.T) {
		body := repositoriesOf(t, listingForge{})
		if !strings.Contains(body, `"fullName":"acme/api"`) || !strings.Contains(body, `"state":"fresh"`) {
			t.Errorf("body: %s", body)
		}
	})
	t.Run("a forge that cannot list them answers an empty list, unavailable", func(t *testing.T) {
		body := repositoriesOf(t, noForge{})
		if !strings.Contains(body, `"repositories":[]`) || !strings.Contains(body, `"state":"unavailable"`) {
			t.Errorf("body: %s", body)
		}
	})
}
