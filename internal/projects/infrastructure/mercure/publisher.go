// Package mercure is the driven adapter that publishes the requests and items events to a Mercure hub, in the messages
// described by api/asyncapi.yaml: request events on /requests, item events on /items.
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

	"github.com/gplanchat/susan/internal/projects/application"
)

// RejectedError means the hub answered with a status other than 2xx. Status is that status.
type RejectedError struct{ Status int }

func (*RejectedError) Error() string { return "The Mercure hub rejected the update." }

// UnreachableError means the hub could not be reached. The cause is chained.
type UnreachableError struct{ Cause error }

func (*UnreachableError) Error() string   { return "The Mercure hub could not be reached." }
func (e *UnreachableError) Unwrap() error { return e.Cause }

// UnsupportedEventError means the event has no message in the AsyncAPI contract. Event names its Go type.
type UnsupportedEventError struct{ Event string }

func (*UnsupportedEventError) Error() string {
	return "The event has no message in the AsyncAPI contract."
}

// EncodingError means the message could not be encoded. The cause is chained.
type EncodingError struct{ Cause error }

func (*EncodingError) Error() string   { return "The event could not be encoded." }
func (e *EncodingError) Unwrap() error { return e.Cause }

// Topics of the contract.
const (
	RequestsTopic = "/requests"
	ItemsTopic    = "/items"
)

type Publisher struct {
	hubURL string
	secret []byte
	issuer string
	client *http.Client
	now    func() time.Time
}

var _ application.Events = (*Publisher)(nil)

// New publishes to the hub at hubURL, which is also the audience of the tokens. Each publication carries a short-lived token
// (HS256) signed with the secret of the hub's trusted issuer.
func New(hubURL string, publisherSecret []byte, issuer string, client *http.Client) *Publisher {
	return &Publisher{hubURL: hubURL, secret: publisherSecret, issuer: issuer, client: client, now: time.Now}
}

// Publish sends each event, in order, on its topic.
func (p *Publisher) Publish(ctx context.Context, events []application.Event) error {
	for _, e := range events {
		topic, message, err := encode(e)
		if err != nil {
			return err
		}
		if err := p.post(ctx, topic, message); err != nil {
			return err
		}
	}
	return nil
}

func (p *Publisher) post(ctx context.Context, topic string, data []byte) error {
	form := url.Values{"topic": {topic}, "data": {string(data)}}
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

func encode(e application.Event) (topic string, message []byte, err error) {
	var m map[string]any
	switch ev := e.(type) {
	case application.RequestOpened:
		topic, m = RequestsTopic, map[string]any{"type": "request.opened", "requestId": ev.RequestID, "itemId": ev.ItemID, "runId": ev.RunID, "kind": ev.Kind, "question": ev.Question, "deadline": ts(ev.Deadline), "at": ts(ev.At)}
	case application.RequestAnswered:
		topic, m = RequestsTopic, map[string]any{"type": "request.answered", "requestId": ev.RequestID, "itemId": ev.ItemID, "runId": ev.RunID, "at": ts(ev.At)}
	case application.RequestOverdue:
		topic, m = RequestsTopic, map[string]any{"type": "request.overdue", "requestId": ev.RequestID, "itemId": ev.ItemID, "runId": ev.RunID, "kind": ev.Kind, "at": ts(ev.At)}
	case application.ItemStatusChanged:
		topic, m = ItemsTopic, map[string]any{"type": "item.status_changed", "itemId": ev.ItemID, "status": ev.Status, "blocked": ev.Blocked, "at": ts(ev.At)}
	default:
		return "", nil, &UnsupportedEventError{Event: fmt.Sprintf("%T", e)}
	}
	message, err = json.Marshal(m)
	if err != nil {
		return "", nil, &EncodingError{Cause: err}
	}
	return topic, message, nil
}

func ts(t time.Time) string { return t.UTC().Format(time.RFC3339) }

// token follows the modern Mercure rules: typ at+jwt, trusted issuer, audience, expiry, and a publish grant for the two topics.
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
				map[string]string{"match": RequestsTopic, "match_type": "exact"},
				map[string]string{"match": ItemsTopic, "match_type": "exact"},
			},
		}},
	})
	signing := enc.EncodeToString([]byte(`{"alg":"HS256","typ":"at+jwt"}`)) + "." + enc.EncodeToString(claims)
	mac := hmac.New(sha256.New, p.secret)
	mac.Write([]byte(signing))
	return signing + "." + enc.EncodeToString(mac.Sum(nil))
}
