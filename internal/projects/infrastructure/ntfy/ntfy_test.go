package ntfy_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gplanchat/susan/internal/projects/application"
	"github.com/gplanchat/susan/internal/projects/domain"
	"github.com/gplanchat/susan/internal/projects/infrastructure/ntfy"
)

type received struct {
	method, auth, contentType string
	body                      map[string]any
}

func server(t *testing.T, status int) (*httptest.Server, *received) {
	t.Helper()
	got := &received{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		got.method, got.auth, got.contentType = r.Method, r.Header.Get("Authorization"), r.Header.Get("Content-Type")
		_ = json.Unmarshal(raw, &got.body)
		w.WriteHeader(status)
	}))
	t.Cleanup(srv.Close)
	return srv, got
}

var note = application.Notification{RequestID: "run-1/q1", Kind: domain.Validation, Question: "Fusionner la PR é ?", Link: "https://factory.example/requests?request=run-1%2Fq1"}

func TestTheMessageCarriesTheQuestionAndTheLinkAsTheClickTarget(t *testing.T) {
	srv, got := server(t, 200)

	err := (&ntfy.Notifier{Server: srv.URL, Topic: "usine", Token: "tk_abc"}).Notify(context.Background(), note)

	if err != nil {
		t.Fatal(err)
	}
	if got.method != "POST" || got.contentType != "application/json" || got.auth != "Bearer tk_abc" {
		t.Errorf("requête : %+v", got)
	}
	b := got.body
	if b["topic"] != "usine" || b["message"] != "Fusionner la PR é ?" || b["click"] != note.Link || b["priority"] != float64(3) {
		t.Errorf("corps : %v", b)
	}
}

func TestAnOverdueNoticeIsUrgent(t *testing.T) {
	srv, got := server(t, 200)
	n := note
	n.Overdue = true

	_ = (&ntfy.Notifier{Server: srv.URL, Topic: "usine"}).Notify(context.Background(), n)

	if got.body["priority"] != float64(5) || got.auth != "" {
		t.Errorf("corps %v, autorisation %q", got.body, got.auth)
	}
}

func TestARejectedMessageReturnsTheStatus(t *testing.T) {
	srv, _ := server(t, 403)

	err := (&ntfy.Notifier{Server: srv.URL, Topic: "usine"}).Notify(context.Background(), note)

	var rejected *ntfy.RejectedError
	if !errors.As(err, &rejected) || rejected.Status != 403 {
		t.Fatalf("erreur : %v", err)
	}
}

func TestAnUnreachableServerReturnsASendErrorWithItsCause(t *testing.T) {
	srv, _ := server(t, 200)
	srv.Close()

	err := (&ntfy.Notifier{Server: srv.URL, Topic: "usine"}).Notify(context.Background(), note)

	var send *ntfy.SendError
	if !errors.As(err, &send) || send.Unwrap() == nil {
		t.Fatalf("erreur : %v", err)
	}
}

func TestNotifyOverrunSendsTheBudgetLink(t *testing.T) {
	srv, got := server(t, 200)
	o := application.OverrunNotice{Project: "acme", Kind: "euros", Spent: 1200, Cap: 1000, Link: "https://dashboard.example/budget?project=acme"}

	err := (&ntfy.Notifier{Server: srv.URL, Topic: "usine", Token: "tk_abc"}).NotifyOverrun(context.Background(), o)

	if err != nil {
		t.Fatal(err)
	}
	if got.method != "POST" || got.contentType != "application/json" || got.auth != "Bearer tk_abc" {
		t.Errorf("requête : %+v", got)
	}
	b := got.body
	if b["topic"] != "usine" || b["title"] != "Plafond atteint : acme" || b["click"] != o.Link {
		t.Errorf("corps : %v", b)
	}
	if msg, _ := b["message"].(string); msg == "" {
		t.Errorf("message vide : %v", b)
	}
}
