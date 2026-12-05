package mercure_test

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gplanchat/susan/internal/runs/domain"
	"github.com/gplanchat/susan/internal/runs/infrastructure/mercure"
)

var at = time.Date(2026, 10, 13, 9, 0, 0, 0, time.UTC)

type hub struct {
	*httptest.Server
	mu    sync.Mutex
	posts []post
}

type post struct {
	auth   string
	topics []string
	data   map[string]any
}

func newHub(t *testing.T, status int) *hub {
	t.Helper()
	h := &hub{}
	h.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		var data map[string]any
		_ = json.Unmarshal([]byte(r.PostForm.Get("data")), &data)
		h.mu.Lock()
		h.posts = append(h.posts, post{auth: r.Header.Get("Authorization"), topics: r.PostForm["topic"], data: data})
		h.mu.Unlock()
		w.WriteHeader(status)
	}))
	t.Cleanup(h.Close)
	return h
}

func TestPublishesEachEventOnTheRunTopicAndTheGlobalTopic(t *testing.T) {
	h := newHub(t, 200)
	pub := mercure.New(h.URL, []byte("secret"), "https://issuer.test", h.Client())

	err := pub.Publish(context.Background(), []domain.Event{
		domain.RunStarted{RunID: "r1", Workflow: "wf", At: at},
		domain.StepChanged{RunID: "r1", Step: "build", Status: domain.StepRunning, At: at},
		domain.RunFinished{RunID: "r1", Status: domain.RunFailed, At: at},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(h.posts) != 3 {
		t.Fatalf("posts = %d", len(h.posts))
	}
	for _, p := range h.posts {
		if strings.Join(p.topics, ",") != "/runs,/runs/r1" {
			t.Fatalf("topics = %v", p.topics)
		}
	}
}

func TestMessagesFollowTheAsyncAPIContract(t *testing.T) {
	h := newHub(t, 200)
	_ = mercure.New(h.URL, []byte("secret"), "https://issuer.test", h.Client()).Publish(context.Background(), []domain.Event{
		domain.RunStarted{RunID: "r1", Workflow: "wf", At: at},
		domain.StepChanged{RunID: "r1", Step: "build", Status: domain.StepRunning, At: at},
		domain.RunFinished{RunID: "r1", Status: domain.RunFailed, At: at},
	})
	want := []map[string]any{
		{"type": "run.started", "runId": "r1", "workflow": "wf", "workflowReadable": false, "at": "2026-10-13T09:00:00Z"},
		{"type": "step.changed", "runId": "r1", "step": "build", "status": "running", "at": "2026-10-13T09:00:00Z"},
		{"type": "run.finished", "runId": "r1", "status": "failed", "at": "2026-10-13T09:00:00Z"},
	}
	for i, p := range h.posts {
		if len(p.data) != len(want[i]) {
			t.Fatalf("message %d = %v", i, p.data)
		}
		for k, v := range want[i] {
			if p.data[k] != v {
				t.Fatalf("message %d field %s = %v, want %v", i, k, p.data[k], v)
			}
		}
	}
}

func TestSignsAShortLivedPublisherTokenForTheHub(t *testing.T) {
	h := newHub(t, 200)
	before := time.Now()
	_ = mercure.New(h.URL, []byte("secret"), "https://issuer.test", h.Client()).Publish(context.Background(), []domain.Event{domain.RunStarted{RunID: "r", At: at}})

	token := strings.TrimPrefix(h.posts[0].auth, "Bearer ")
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		t.Fatalf("token = %q", token)
	}
	mac := hmac.New(sha256.New, []byte("secret"))
	mac.Write([]byte(parts[0] + "." + parts[1]))
	if parts[2] != base64.RawURLEncoding.EncodeToString(mac.Sum(nil)) {
		t.Fatal("bad signature")
	}

	var header struct{ Alg, Typ string }
	var claims struct {
		Iss, Aud string
		Exp      int64
		Details  []struct {
			Type    string `json:"type"`
			Actions []string
			Topics  []struct {
				Match     string
				MatchType string `json:"match_type"`
			}
		} `json:"authorization_details"`
	}
	decode := func(part string, into any) {
		raw, _ := base64.RawURLEncoding.DecodeString(part)
		if err := json.Unmarshal(raw, into); err != nil {
			t.Fatal(err)
		}
	}
	decode(parts[0], &header)
	decode(parts[1], &claims)

	if header.Alg != "HS256" || header.Typ != "at+jwt" {
		t.Fatalf("header = %+v", header)
	}
	if claims.Iss != "https://issuer.test" || claims.Aud != h.URL {
		t.Fatalf("claims = %+v", claims)
	}
	if exp := time.Unix(claims.Exp, 0); !exp.After(before) || exp.After(before.Add(10*time.Minute)) {
		t.Fatalf("exp = %v", exp)
	}
	if len(claims.Details) != 1 || claims.Details[0].Type != "https://mercure.rocks/authorization-detail" ||
		strings.Join(claims.Details[0].Actions, ",") != "publish" || len(claims.Details[0].Topics) == 0 {
		t.Fatalf("authorization_details = %+v", claims.Details)
	}
}

func TestReportsARejectedPublication(t *testing.T) {
	h := newHub(t, http.StatusForbidden)
	err := mercure.New(h.URL, []byte("secret"), "https://issuer.test", h.Client()).Publish(context.Background(), []domain.Event{domain.RunStarted{RunID: "r", At: at}})

	var rejected *mercure.RejectedError
	if !errors.As(err, &rejected) || rejected.Status != http.StatusForbidden {
		t.Fatalf("err = %v", err)
	}
}

func TestReportsAnUnreachableHubWithItsCause(t *testing.T) {
	h := newHub(t, 200)
	h.Close()
	err := mercure.New(h.URL, []byte("secret"), "https://issuer.test", h.Client()).Publish(context.Background(), []domain.Event{domain.RunStarted{RunID: "r", At: at}})

	var unreachable *mercure.UnreachableError
	if !errors.As(err, &unreachable) || errors.Unwrap(err) == nil {
		t.Fatalf("err = %v", err)
	}
}

type foreignEvent struct{ domain.RunStarted }

func TestRefusesAnEventThatHasNoMessageInTheContract(t *testing.T) {
	h := newHub(t, 200)
	err := mercure.New(h.URL, []byte("secret"), "https://issuer.test", h.Client()).Publish(context.Background(), []domain.Event{foreignEvent{}})

	var unsupported *mercure.UnsupportedEventError
	if !errors.As(err, &unsupported) || unsupported.Event == "" || len(h.posts) != 0 {
		t.Fatalf("err = %v posts = %d", err, len(h.posts))
	}
}

func TestTheStartedMessageCarriesTheProjectOnlyWhenOneIsKnown(t *testing.T) {
	h := newHub(t, 200)
	_ = mercure.New(h.URL, []byte("secret"), "https://issuer.test", h.Client()).Publish(context.Background(), []domain.Event{
		domain.RunStarted{RunID: "r1", Workflow: "wf", Project: "park", At: at},
		domain.RunStarted{RunID: "r2", Workflow: "wf", At: at},
	})
	if len(h.posts) != 2 || h.posts[0].data["project"] != "park" {
		t.Fatalf("with a project: %v", h.posts)
	}
	if _, present := h.posts[1].data["project"]; present {
		t.Fatalf("an unknown project must be absent, not empty: %v", h.posts[1].data)
	}
}
