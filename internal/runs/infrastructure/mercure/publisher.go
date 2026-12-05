// Package mercure is the driven adapter that publishes run events to a Mercure hub,
// in the messages described by api/asyncapi.yaml.
package mercure

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/gplanchat/susan/internal/runs/domain"
)

type RejectedError struct{ Status int }

func (*RejectedError) Error() string { return "The Mercure hub rejected the update." }

type UnreachableError struct{ Cause error }

func (*UnreachableError) Error() string   { return "The Mercure hub could not be reached." }
func (e *UnreachableError) Unwrap() error { return e.Cause }

type UnsupportedEventError struct{ Event string }

func (*UnsupportedEventError) Error() string {
	return "The event has no message in the AsyncAPI contract."
}

type EncodingError struct{ Cause error }

func (*EncodingError) Error() string   { return "The event could not be encoded." }
func (e *EncodingError) Unwrap() error { return e.Cause }

type Publisher struct {
	hubURL string
	secret []byte
	issuer string
	client *http.Client
	now    func() time.Time
}

// New publishes to the hub at hubURL, which is also the audience of the tokens. Each publication
// carries a short-lived token (HS256) signed with the secret of the hub's trusted issuer.
func New(hubURL string, publisherSecret []byte, issuer string, client *http.Client) *Publisher {
	return &Publisher{hubURL: hubURL, secret: publisherSecret, issuer: issuer, client: client, now: time.Now}
}

// Publish sends each event, in order, on the topic of its run and on the global topic.
func (p *Publisher) Publish(ctx context.Context, events []domain.Event) error {
	for _, e := range events {
		runID, message, err := encode(e)
		if err != nil {
			return err
		}
		if err := p.post(ctx, []string{"/runs", "/runs/" + runID}, message); err != nil {
			return err
		}
	}
	return nil
}

func (p *Publisher) post(ctx context.Context, topics []string, data []byte) error {
	form := url.Values{"topic": topics, "data": {string(data)}}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, p.hubURL, strings.NewReader(form.Encode()))
	if err != nil {
		return &UnreachableError{Cause: err}
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Authorization", "Bearer "+p.token())
	res, err := p.client.Do(req)
	if err != nil {
		return &UnreachableError{Cause: err}
	}
	defer res.Body.Close()
	if res.StatusCode < 200 || res.StatusCode > 299 {
		return &RejectedError{Status: res.StatusCode}
	}
	return nil
}

func encode(e domain.Event) (runID string, message []byte, err error) {
	var m map[string]any
	switch ev := e.(type) {
	case domain.RunStarted:
		runID, m = string(ev.RunID), map[string]any{"type": "run.started", "runId": ev.RunID, "workflow": ev.Workflow, "workflowReadable": ev.WorkflowReadable, "at": ts(ev.At)}
		if ev.Project != "" { // optional in the contract: only when a source knows the project
			m["project"] = ev.Project
		}
	case domain.StepChanged:
		runID, m = string(ev.RunID), map[string]any{"type": "step.changed", "runId": ev.RunID, "step": ev.Step, "status": ev.Status, "at": ts(ev.At)}
	case domain.RunFinished:
		runID, m = string(ev.RunID), map[string]any{"type": "run.finished", "runId": ev.RunID, "status": ev.Status, "at": ts(ev.At)}
	default:
		return "", nil, &UnsupportedEventError{Event: fmt.Sprintf("%T", e)}
	}
	message, err = json.Marshal(m)
	if err != nil {
		return "", nil, &EncodingError{Cause: err}
	}
	return runID, message, nil
}

func ts(t time.Time) string { return t.UTC().Format(time.RFC3339) }

// token follows the modern Mercure rules: typ at+jwt, trusted issuer, audience, expiry, and a
// publish grant for the topics of the dashboard.
func (p *Publisher) token() string {
	enc := base64.RawURLEncoding
	claims, _ := json.Marshal(map[string]any{
		"iss": p.issuer,
		"aud": p.hubURL,
		"exp": p.now().Add(5 * time.Minute).Unix(),
		"authorization_details": []any{map[string]any{
			"type":    "https://mercure.rocks/authorization-detail",
			"actions": []string{"publish"},
			"topics": []any{
				map[string]string{"match": "/runs", "match_type": "exact"},
				map[string]string{"match": "/runs/*", "match_type": "urlpattern"},
			},
		}},
	})
	signing := enc.EncodeToString([]byte(`{"alg":"HS256","typ":"at+jwt"}`)) + "." + enc.EncodeToString(claims)
	mac := hmac.New(sha256.New, p.secret)
	mac.Write([]byte(signing))
	return signing + "." + enc.EncodeToString(mac.Sum(nil))
}
