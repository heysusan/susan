// Package ntfy is the driven adapter of the Notifier port over a ntfy server: one JSON POST per notification, with the link
// to the request as the click target of the push.
package ntfy

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"time"

	"github.com/gplanchat/susan/internal/projects/application"
)

// Notifier publishes to one topic of a ntfy server.
type Notifier struct {
	Server string       // base URL of the ntfy server, without a trailing slash
	Topic  string       // topic you subscribe to on your phone
	Token  string       // access token of the topic; empty for an open topic
	Client *http.Client // nil means a client with a 10 s timeout
}

var _ application.Notifier = (*Notifier)(nil)

type message struct {
	Topic    string   `json:"topic"`
	Title    string   `json:"title"`
	Message  string   `json:"message"`
	Click    string   `json:"click"`
	Priority int      `json:"priority"`
	Tags     []string `json:"tags"`
}

func (n *Notifier) Notify(ctx context.Context, note application.Notification) error {
	m := message{Topic: n.Topic, Title: "Question en attente", Message: note.Question, Click: note.Link, Priority: 3, Tags: []string{string(note.Kind)}}
	if note.Overdue {
		m.Title, m.Priority, m.Tags = "Délai dépassé, réponse attendue", 5, append(m.Tags, "warning")
	}
	return n.send(ctx, m)
}

func (n *Notifier) send(ctx context.Context, m message) error {
	body, err := json.Marshal(m)
	if err != nil {
		return &SendError{Op: "encode the message", Err: err}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, n.Server, bytes.NewReader(body))
	if err != nil {
		return &SendError{Op: "build the request", Err: err}
	}
	req.Header.Set("Content-Type", "application/json")
	if n.Token != "" {
		req.Header.Set("Authorization", "Bearer "+n.Token)
	}
	client := n.Client
	if client == nil {
		client = &http.Client{Timeout: 10 * time.Second}
	}
	resp, err := client.Do(req)
	if err != nil {
		return &SendError{Op: "send the message", Err: err}
	}
	defer resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		return &RejectedError{Status: resp.StatusCode}
	}
	return nil
}

var _ application.OverrunNotifier = (*Notifier)(nil)

// NotifyOverrun publishes that a cap of a project is exhausted, with the budget page of the project as the click target.
func (n *Notifier) NotifyOverrun(ctx context.Context, o application.OverrunNotice) error {
	return n.send(ctx, message{
		Topic:    n.Topic,
		Title:    "Plafond atteint : " + o.Project,
		Message:  fmt.Sprintf("Plafond %s : %d consommés sur %d. Relevez le plafond ou attendez la période suivante.", o.Kind, o.Spent, o.Cap),
		Click:    o.Link,
		Priority: 5,
		Tags:     []string{"budget", "warning"},
	})
}
