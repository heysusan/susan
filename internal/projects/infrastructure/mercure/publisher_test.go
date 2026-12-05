package mercure_test

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/santhosh-tekuri/jsonschema/v6"
	"gopkg.in/yaml.v3"

	"github.com/gplanchat/susan/internal/projects/application"
	"github.com/gplanchat/susan/internal/projects/domain"
	"github.com/gplanchat/susan/internal/projects/infrastructure/mercure"
)

var at = time.Date(2026, 11, 2, 9, 0, 0, 0, time.UTC)

type post struct {
	auth   string
	topics []string
	raw    string
	data   map[string]any
}

type hub struct {
	*httptest.Server
	mu    sync.Mutex
	posts []post
}

func newHub(t *testing.T, status int) *hub {
	t.Helper()
	h := &hub{}
	h.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		var data map[string]any
		_ = json.Unmarshal([]byte(r.PostForm.Get("data")), &data)
		h.mu.Lock()
		h.posts = append(h.posts, post{auth: r.Header.Get("Authorization"), topics: r.PostForm["topic"], raw: r.PostForm.Get("data"), data: data})
		h.mu.Unlock()
		w.WriteHeader(status)
	}))
	t.Cleanup(h.Close)
	return h
}

func schemaFor(t *testing.T, name string) *jsonschema.Schema {
	t.Helper()
	raw, err := os.ReadFile("../../../../api/asyncapi.yaml")
	if err != nil {
		t.Fatal(err)
	}
	var doc any
	if err := yaml.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	asJSON, _ := json.Marshal(doc)
	parsed, err := jsonschema.UnmarshalJSON(bytes.NewReader(asJSON))
	if err != nil {
		t.Fatal(err)
	}
	c := jsonschema.NewCompiler()
	c.AssertFormat()
	if err := c.AddResource("asyncapi.json", parsed); err != nil {
		t.Fatal(err)
	}
	s, err := c.Compile("asyncapi.json#/components/schemas/" + name)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestEachEventGoesOnItsTopicInTheShapeOfTheContract(t *testing.T) {
	h := newHub(t, 200)
	pub := mercure.New(h.URL, []byte("secret"), "https://issuer.test", h.Client())
	events := []application.Event{
		application.RequestOpened{RequestID: "run-1/q1", ItemID: "a", RunID: "run-1", Kind: domain.Decision, Question: "A ou B ?", Deadline: at.Add(time.Hour), At: at},
		application.RequestAnswered{RequestID: "run-1/q1", ItemID: "a", RunID: "run-1", At: at},
		application.RequestOverdue{RequestID: "run-1/q1", ItemID: "a", RunID: "run-1", Kind: domain.Validation, At: at},
		application.ItemStatusChanged{ItemID: "a", Status: domain.AwaitingAnswer, Blocked: true, At: at},
	}
	schemas := []string{"RequestOpened", "RequestAnswered", "RequestOverdue", "ItemStatusChanged"}
	topics := []string{"/requests", "/requests", "/requests", "/items"}

	if err := pub.Publish(context.Background(), events); err != nil {
		t.Fatal(err)
	}

	if len(h.posts) != 4 {
		t.Fatalf("envois : %d", len(h.posts))
	}
	for i, p := range h.posts {
		if strings.Join(p.topics, ",") != topics[i] {
			t.Errorf("événement %d : sujets %v", i, p.topics)
		}
		value, _ := jsonschema.UnmarshalJSON(strings.NewReader(p.raw))
		if err := schemaFor(t, schemas[i]).Validate(value); err != nil {
			t.Errorf("événement %d ne respecte pas %s : %v\n%s", i, schemas[i], err, p.raw)
		}
	}
}

func TestAStatusChangeCarriesTheEnglishStatusValue(t *testing.T) {
	h := newHub(t, 200)
	pub := mercure.New(h.URL, []byte("secret"), "https://issuer.test", h.Client())

	if err := pub.Publish(context.Background(), []application.Event{application.ItemStatusChanged{ItemID: "a", Status: domain.Ready, At: at}}); err != nil {
		t.Fatal(err)
	}

	raw := h.posts[0].raw
	if !strings.Contains(raw, `"status":"ready"`) {
		t.Errorf("published event: %s", raw)
	}
	for _, french := range []string{"pret", "en-cours", "attend-reponse", "en-revue", "termine"} {
		if strings.Contains(raw, french) {
			t.Errorf("published event carries %q: %s", french, raw)
		}
	}
}

func TestEveryPublicationCarriesAShortLivedSignedTokenGrantingTheTwoTopics(t *testing.T) {
	h := newHub(t, 200)
	secret := []byte("secret")
	pub := mercure.New(h.URL, secret, "https://issuer.test", h.Client())

	_ = pub.Publish(context.Background(), []application.Event{application.RequestAnswered{RequestID: "r", ItemID: "a", RunID: "run", At: at}})

	token := strings.TrimPrefix(h.posts[0].auth, "Bearer ")
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		t.Fatalf("jeton : %q", token)
	}
	mac := hmac.New(sha256.New, secret)
	mac.Write([]byte(parts[0] + "." + parts[1]))
	if parts[2] != base64.RawURLEncoding.EncodeToString(mac.Sum(nil)) {
		t.Error("signature fausse")
	}
	claims, _ := base64.RawURLEncoding.DecodeString(parts[1])
	var c struct {
		Iss, Aud string
		Exp      int64
		Details  []struct {
			Actions []string `json:"actions"`
			Topics  []struct{ Match, MatchType string }
		} `json:"authorization_details"`
	}
	_ = json.Unmarshal(claims, &c)
	if c.Iss != "https://issuer.test" || c.Aud != h.URL || len(c.Details) != 1 || c.Details[0].Actions[0] != "publish" || len(c.Details[0].Topics) != 2 {
		t.Errorf("revendications : %s", claims)
	}
	if time.Until(time.Unix(c.Exp, 0)) > 6*time.Minute {
		t.Error("jeton trop durable")
	}
}

func TestAHubThatRefusesOrIsGoneGivesTypedErrors(t *testing.T) {
	refusing := newHub(t, 403)
	err := mercure.New(refusing.URL, []byte("s"), "i", refusing.Client()).Publish(context.Background(), []application.Event{application.ItemStatusChanged{ItemID: "a", Status: domain.Backlog, At: at}})
	var rejected *mercure.RejectedError
	if !errors.As(err, &rejected) || rejected.Status != 403 {
		t.Fatalf("refus : %v", err)
	}
	refusing.Close()
	err = mercure.New(refusing.URL, []byte("s"), "i", http.DefaultClient).Publish(context.Background(), []application.Event{application.ItemStatusChanged{ItemID: "a", Status: domain.Backlog, At: at}})
	var gone *mercure.UnreachableError
	if !errors.As(err, &gone) || gone.Unwrap() == nil {
		t.Fatalf("hub absent : %v", err)
	}
}

func TestAnEventWithoutMessageIsRefusedBeforeAnyRequest(t *testing.T) {
	h := newHub(t, 200)
	err := mercure.New(h.URL, []byte("s"), "i", h.Client()).Publish(context.Background(), []application.Event{nil})
	var unsupported *mercure.UnsupportedEventError
	if !errors.As(err, &unsupported) || len(h.posts) != 0 {
		t.Fatalf("erreur %v, envois %d", err, len(h.posts))
	}
}
