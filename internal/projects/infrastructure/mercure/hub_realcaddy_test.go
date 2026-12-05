//go:build realcaddy

package mercure_test

import (
	"bufio"
	"context"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gplanchat/susan/internal/projects/application"
	"github.com/gplanchat/susan/internal/projects/domain"
	"github.com/gplanchat/susan/internal/projects/infrastructure/mercure"
)

// Essai de bout en bout avec le vrai hub Mercure de Caddy (dist/caddy, scripts/build-caddy.sh) :
//
//	CADDY_BIN=$PWD/dist/caddy go test -tags realcaddy -run RealHub ./internal/projects/infrastructure/mercure
//
// Le publieur du projet émet des événements, un abonné SSE anonyme les reçoit sur les sujets du contrat.

const secret = "0123456789abcdef0123456789abcdef"

func freePort(t *testing.T) int {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	return l.Addr().(*net.TCPAddr).Port
}

func startHub(t *testing.T) string {
	t.Helper()
	bin := os.Getenv("CADDY_BIN")
	if bin == "" {
		t.Skip("CADDY_BIN n'est pas défini")
	}
	port := freePort(t)
	hub := fmt.Sprintf("http://127.0.0.1:%d/.well-known/mercure", port)
	caddyfile := fmt.Sprintf(`{
	admin off
	auto_https off
}
:%d {
	route {
		mercure {
			issuer https://localhost {
				publisher {
					jwt %s
				}
			}
			resource_identifier %s
			anonymous
		}
	}
}
`, port, secret, hub)
	path := filepath.Join(t.TempDir(), "Caddyfile")
	if err := os.WriteFile(path, []byte(caddyfile), 0o600); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(bin, "run", "--config", path)
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cmd.Process.Kill(); _ = cmd.Wait() })
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if resp, err := http.Get(fmt.Sprintf("http://127.0.0.1:%d/.well-known/mercure", port)); err == nil {
			resp.Body.Close()
			return hub
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Fatal("le hub ne répond pas")
	return ""
}

// subscribe reads the data lines of the topic until the context ends.
func subscribe(ctx context.Context, t *testing.T, hub, topic string) <-chan string {
	t.Helper()
	out := make(chan string, 16)
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, hub+"?match="+topic, nil)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	go func() {
		defer resp.Body.Close()
		defer close(out)
		sc := bufio.NewScanner(resp.Body)
		for sc.Scan() {
			if data, ok := strings.CutPrefix(sc.Text(), "data: "); ok {
				out <- data
			}
		}
	}()
	return out
}

func TestRealHubDeliversTheRequestAndItemEventsOnTheirTopics(t *testing.T) {
	hub := startHub(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	requests, items := subscribe(ctx, t, hub, "/requests"), subscribe(ctx, t, hub, "/items")
	time.Sleep(300 * time.Millisecond) // the subscriptions are in place before the first publication
	pub := mercure.New(hub, []byte(secret), "https://localhost", http.DefaultClient)

	err := pub.Publish(ctx, []application.Event{
		application.RequestOpened{RequestID: "run-1/q1", ItemID: "a", RunID: "run-1", Kind: domain.Decision, Question: "A ou B ?", Deadline: time.Now().Add(time.Hour), At: time.Now()},
		application.ItemStatusChanged{ItemID: "a", Status: domain.AwaitingAnswer, At: time.Now()},
	})
	if err != nil {
		t.Fatal(err)
	}

	want := func(ch <-chan string, contains string) {
		t.Helper()
		select {
		case got := <-ch:
			if !strings.Contains(got, contains) {
				t.Errorf("message %q ne contient pas %q", got, contains)
			}
		case <-time.After(5 * time.Second):
			t.Errorf("aucun message contenant %q", contains)
		}
	}
	want(requests, `"type":"request.opened"`)
	want(items, `"type":"item.status_changed"`)
}

func TestRealHubRefusesAnUnsignedPublication(t *testing.T) {
	hub := startHub(t)

	err := mercure.New(hub, []byte("another-secret-of-32-bytes-or-more!!"), "https://localhost", http.DefaultClient).Publish(context.Background(), []application.Event{application.ItemStatusChanged{ItemID: "a", Status: domain.Backlog, At: time.Now()}})

	if err == nil {
		t.Fatal("le hub accepte une publication signée avec un autre secret")
	}
}
