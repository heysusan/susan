package httpapi_test

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gplanchat/susan/internal/operator/application"
	"github.com/gplanchat/susan/internal/operator/ui/httpapi"
)

const clusterToken = "sk-ant-oat01-secret-value"

// memClusterKey is the Secret nexus-model-credential in memory; err, when set, is what Get and Put return.
type memClusterKey struct {
	key   application.ClusterModelKey
	found bool
	err   error
}

func (m *memClusterKey) Get(context.Context) (application.ClusterModelKey, bool, error) {
	return m.key, m.found, m.err
}

func (m *memClusterKey) Put(_ context.Context, key application.ClusterModelKey) error {
	if m.err != nil {
		return m.err
	}
	m.key, m.found = key, true
	return nil
}

func modelAPI(store *memClusterKey, admin bool, log *bytes.Buffer) http.Handler {
	at := time.Date(2026, 11, 30, 9, 0, 0, 0, time.UTC)
	opts := httpapi.Options{
		ModelCredential: &application.ModelCredentialAdmin{Store: store, Clock: func() time.Time { return at }},
		Log:             slog.New(slog.NewTextHandler(log, nil)),
	}
	if admin {
		opts.Admin = httpapi.BearerToken("admin-token")
	}
	return httpapi.NewHandler(nil, httpapi.BearerToken("run-token"), opts)
}

func send(h http.Handler, method, token, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, "/v1/model-credential", strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+token)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func TestTheKeyOfTheClusterIsSetWithTheAdminTokenAndNeverSentBack(t *testing.T) {
	store, log := &memClusterKey{}, &bytes.Buffer{}
	h := modelAPI(store, true, log)

	if rec := send(h, http.MethodPut, "run-token", `{"value":"`+clusterToken+`"}`); rec.Code != http.StatusUnauthorized || store.found {
		t.Fatalf("with the token of the runs: %d, stored %v; want 401 and nothing stored", rec.Code, store.found)
	}
	rec := send(h, http.MethodPut, "admin-token", `{"value":"`+clusterToken+`"}`)
	if rec.Code != http.StatusOK || store.key.Value != clusterToken {
		t.Fatalf("status %d, body %s", rec.Code, rec.Body)
	}
	var out map[string]any
	must(t, json.Unmarshal(rec.Body.Bytes(), &out))
	want := map[string]any{"set": true, "kind": "claude-code-oauth-token", "updated_at": "2026-11-30T09:00:00Z"}
	if len(out) != len(want) {
		t.Errorf("answer = %v, want %v", out, want)
	}
	for k, v := range want {
		if out[k] != v {
			t.Errorf("answer[%s] = %v, want %v", k, out[k], v)
		}
	}
	if rec.Header().Get("Cache-Control") != "no-store" {
		t.Error("the answer may be cached")
	}
	for _, where := range []string{rec.Body.String(), log.String()} {
		if strings.Contains(where, clusterToken) {
			t.Errorf("the value leaks: %q", where)
		}
	}
}

func TestTheKeyOfTheClusterIsDescribedWithoutItsValue(t *testing.T) {
	h := modelAPI(&memClusterKey{}, true, &bytes.Buffer{})
	if rec := send(h, http.MethodGet, "admin-token", ""); rec.Code != http.StatusOK || strings.TrimSpace(rec.Body.String()) != `{"set":false}` {
		t.Fatalf("not set: status %d, body %s", rec.Code, rec.Body)
	}
	h = modelAPI(&memClusterKey{key: application.ClusterModelKey{Value: "sk-ant-api03-v", UpdatedAt: time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)}, found: true}, true, &bytes.Buffer{})
	rec := send(h, http.MethodGet, "admin-token", "")
	if rec.Code != http.StatusOK || strings.TrimSpace(rec.Body.String()) != `{"set":true,"kind":"anthropic-api-key","updated_at":"2026-11-01T00:00:00Z"}` {
		t.Fatalf("set: status %d, body %s", rec.Code, rec.Body)
	}
	if rec := send(h, http.MethodGet, "run-token", ""); rec.Code != http.StatusUnauthorized {
		t.Errorf("with the token of the runs: %d, want 401", rec.Code)
	}
}

func TestTheRoutesOfTheKeyOfTheClusterAreOffWithoutAnAdminToken(t *testing.T) {
	rec := send(modelAPI(&memClusterKey{}, false, &bytes.Buffer{}), http.MethodPut, "run-token", `{"value":"v"}`)
	if rec.Code != http.StatusServiceUnavailable || !strings.Contains(code(t, rec), "admin_disabled") {
		t.Fatalf("status %d, body %s; want 503 admin_disabled", rec.Code, rec.Body)
	}
}

func TestAnInvalidKeyOfTheClusterIsRefused(t *testing.T) {
	store := &memClusterKey{}
	h := modelAPI(store, true, &bytes.Buffer{})
	for body, want := range map[string]string{
		`{"value":"  "}`:            "422 model_credential_invalid",
		`{}`:                        "422 model_credential_invalid",
		`{"value":"v","kind":"x"}`:  "400 input_invalid",
		`{"value":"v"} {"value":1}`: "400 input_invalid",
	} {
		rec := send(h, http.MethodPut, "admin-token", body)
		if got := strings.Fields(code(t, rec))[0]; rec.Code != map[bool]int{true: 422, false: 400}[strings.HasPrefix(want, "422")] || got != strings.Fields(want)[1] {
			t.Errorf("%s: status %d, code %s; want %s", body, rec.Code, got, want)
		}
	}
	if store.found {
		t.Error("a refused value was stored")
	}
}

func TestAKeyOfTheClusterWithoutItsSecretAsksToUpgradeTheChart(t *testing.T) {
	store := &memClusterKey{err: &application.ModelCredentialStoreMissingError{Namespace: "nexus-system", Secret: "nexus-model-credential"}}
	rec := send(modelAPI(store, true, &bytes.Buffer{}), http.MethodPut, "admin-token", `{"value":"v"}`)
	got := code(t, rec)
	if rec.Code != http.StatusServiceUnavailable || !strings.HasPrefix(got, "model_credential_store_missing ") ||
		!strings.Contains(got, "nexus-model-credential") || !strings.Contains(got, "nexus-factory") {
		t.Fatalf("status %d, body %s; want 503 naming the Secret and the chart", rec.Code, rec.Body)
	}
}
