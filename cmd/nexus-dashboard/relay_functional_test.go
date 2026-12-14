package main

import (
	"bufio"
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/http/httptrace"
	"net/url"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	opapp "github.com/gplanchat/susan/internal/operator/application"
	"github.com/gplanchat/susan/internal/projects/ui/httpapi"
)

const relayClientToken = "client-secret"

// syncBuffer is the journal of a test: the relay writes to it from the goroutines of the server.
type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.buf.Write(p)
}

func (s *syncBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.buf.String()
}

type recordedRequest struct {
	method, path, query string
	header              http.Header
	body                []byte
}

// fakeOperator records each request it receives and answers with respond.
type fakeOperator struct {
	srv     *httptest.Server
	mu      sync.Mutex
	calls   int
	last    recordedRequest
	respond http.HandlerFunc
}

func newFakeOperator(t *testing.T, respond http.HandlerFunc) *fakeOperator {
	t.Helper()
	op := &fakeOperator{respond: respond}
	op.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		op.mu.Lock()
		op.calls++
		op.last = recordedRequest{method: r.Method, path: r.URL.Path, query: r.URL.RawQuery, header: r.Header.Clone(), body: body}
		op.mu.Unlock()
		op.respond(w, r)
	}))
	t.Cleanup(op.srv.Close)
	return op
}

func (o *fakeOperator) received() (int, recordedRequest) {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.calls, o.last
}

// buildRelayDashboard builds the dashboard in front of the operator at operatorURL, with a journal at the Debug level.
func buildRelayDashboard(t *testing.T, operatorURL string) (*app, *syncBuffer) {
	t.Helper()
	cfg, err := parse(env(map[string]string{
		"NEXUS_DASHBOARD_DB": filepath.Join(t.TempDir(), "db.sqlite"), "NEXUS_OPERATOR_URL": operatorURL,
	}), func(name string) ([]byte, error) {
		switch name {
		case "token-key":
			return []byte(strings.Repeat("k", 32)), nil
		case "client-token":
			return []byte(relayClientToken + "\n"), nil
		}
		return []byte("operator-secret"), nil
	})
	if err != nil {
		t.Fatal(err)
	}
	journal := &syncBuffer{}
	a, err := build(cfg, noForge{}, slog.New(slog.NewTextHandler(journal, &slog.HandlerOptions{Level: slog.LevelDebug})))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { a.db.Close() })
	return a, journal
}

func relayRequest(t *testing.T, ctx context.Context, method, target, token string, header http.Header) *http.Request {
	t.Helper()
	req, err := http.NewRequestWithContext(ctx, method, target, nil)
	if err != nil {
		t.Fatal(err)
	}
	for k, v := range header {
		req.Header[k] = v
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	return req
}

func relayCall(t *testing.T, method, target, token string, header http.Header) (*http.Response, []byte) {
	t.Helper()
	resp, err := http.DefaultClient.Do(relayRequest(t, context.Background(), method, target, token, header))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	return resp, body
}

type relayProblem struct {
	Type   string `json:"type"`
	Title  string `json:"title"`
	Status int    `json:"status"`
	Code   string `json:"code"`
	Detail string `json:"detail"`
}

func decodeProblem(t *testing.T, body []byte) relayProblem {
	t.Helper()
	var p relayProblem
	if err := json.Unmarshal(body, &p); err != nil {
		t.Fatalf("corps qui n'est pas un document de problème : %q (%v)", body, err)
	}
	return p
}

// statusWriter records the statuses that the dashboard writes; Unwrap keeps Flush and the read deadline reachable.
type statusWriter struct {
	http.ResponseWriter
	mu       *sync.Mutex
	statuses *[]int
}

func (w statusWriter) WriteHeader(code int) {
	w.mu.Lock()
	*w.statuses = append(*w.statuses, code)
	w.mu.Unlock()
	w.ResponseWriter.WriteHeader(code)
}

func (w statusWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

func (w statusWriter) Flush() { http.NewResponseController(w.ResponseWriter).Flush() } //nolint:errcheck // best effort

func jsonAnswer(status int, body string) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = io.WriteString(w, body)
	}
}

// Scenarios "Annulation relayée" and "Annulation journalisée".
func TestARelayedCancelReachesTheOperatorWithItsTokenWithoutTheClientCredentials(t *testing.T) {
	op := newFakeOperator(t, jsonAnswer(http.StatusAccepted, `{"id":"r1","state":"cancelling"}`))
	a, journal := buildRelayDashboard(t, op.srv.URL)
	srv := httptest.NewServer(a.handler)
	t.Cleanup(srv.Close)

	var clientAddr string
	trace := &httptrace.ClientTrace{GotConn: func(info httptrace.GotConnInfo) { clientAddr = info.Conn.LocalAddr().String() }}
	req := relayRequest(t, httptrace.WithClientTrace(context.Background(), trace), "POST", srv.URL+"/api/operator/v1/runs/r1/cancel",
		relayClientToken, http.Header{"Cookie": {"session=abc"}})
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()

	calls, got := op.received()
	if calls != 1 {
		t.Fatalf("appels de l'opérateur : %d, attendu 1", calls)
	}
	if got.method != "POST" || got.path != "/v1/runs/r1/cancel" {
		t.Errorf("l'opérateur reçoit %s %s, attendu POST /v1/runs/r1/cancel", got.method, got.path)
	}
	if auth := got.header.Get("Authorization"); auth != "Bearer operator-secret" {
		t.Errorf("Authorization reçu par l'opérateur : %q, attendu le jeton de l'opérateur", auth)
	}
	if cookie := got.header.Get("Cookie"); cookie != "" {
		t.Errorf("l'opérateur reçoit le Cookie du client : %q", cookie)
	}
	for _, values := range got.header {
		for _, v := range values {
			if strings.Contains(v, relayClientToken) {
				t.Errorf("l'opérateur reçoit le jeton client dans un en-tête : %q", v)
			}
		}
	}
	if resp.StatusCode != http.StatusAccepted || string(body) != `{"id":"r1","state":"cancelling"}` {
		t.Errorf("le client reçoit %d %q, attendu la réponse de l'opérateur", resp.StatusCode, body)
	}
	log := journal.String()
	if !strings.Contains(log, "r1") || clientAddr == "" || !strings.Contains(log, clientAddr) {
		t.Errorf("le journal ne porte pas r1 et l'adresse du client %q :\n%s", clientAddr, log)
	}
}

// Scenario "Requête transmise".
func TestTheQueryStringOfARelayedRequestReachesTheOperator(t *testing.T) {
	op := newFakeOperator(t, jsonAnswer(http.StatusOK, `{"runs":[]}`))
	a, _ := buildRelayDashboard(t, op.srv.URL)
	srv := httptest.NewServer(a.handler)
	t.Cleanup(srv.Close)

	cases := []struct{ name, target, path, query string }{
		{"runs listed by project and state", "/api/operator/v1/runs?project=p&state=running", "/v1/runs", "project=p&state=running"},
		{"usage read by project since a date", "/api/operator/v1/usage?project=p&since=x", "/v1/usage", "project=p&since=x"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			resp, _ := relayCall(t, "GET", srv.URL+c.target, relayClientToken, nil)
			_, got := op.received()
			if resp.StatusCode != http.StatusOK || got.method != "GET" || got.path != c.path || got.query != c.query {
				t.Errorf("statut %d, l'opérateur reçoit %s %s?%s, attendu GET %s?%s", resp.StatusCode, got.method, got.path, got.query, c.path, c.query)
			}
		})
	}
}

// Scenario "Requête transmise", with an operator URL that has a path.
func TestThePathOfTheOperatorURLPrefixesTheRelayedPath(t *testing.T) {
	op := newFakeOperator(t, jsonAnswer(http.StatusOK, `{"id":"r1"}`))
	a, _ := buildRelayDashboard(t, op.srv.URL+"/prefix")
	srv := httptest.NewServer(a.handler)
	t.Cleanup(srv.Close)

	resp, _ := relayCall(t, "GET", srv.URL+"/api/operator/v1/runs/r1", relayClientToken, nil)
	calls, got := op.received()
	if calls != 1 || got.path != "/prefix/v1/runs/r1" {
		t.Errorf("statut %d, l'opérateur reçoit %q en %d appels, attendu /prefix/v1/runs/r1", resp.StatusCode, got.path, calls)
	}
	if strings.Contains(got.path, "/api/operator") {
		t.Errorf("le chemin reçu par l'opérateur garde /api/operator : %q", got.path)
	}
}

func assertNotRelayed(t *testing.T, op *fakeOperator, srvURL, method, target string) {
	t.Helper()
	resp, body := relayCall(t, method, srvURL+target, relayClientToken, nil)
	if resp.StatusCode != http.StatusNotFound {
		t.Errorf("statut %d, attendu 404", resp.StatusCode)
	}
	if ct := resp.Header.Get("Content-Type"); ct != "application/problem+json" {
		t.Errorf("Content-Type %q, attendu application/problem+json", ct)
	}
	if method != "HEAD" {
		p := decodeProblem(t, body)
		if p.Code != "route_not_relayed" || p.Type != httpapi.ProblemBase+"route-not-relayed" {
			t.Errorf("problème %+v, attendu route_not_relayed de type %s", p, httpapi.ProblemBase+"route-not-relayed")
		}
	}
	if calls, _ := op.received(); calls != 0 {
		t.Errorf("l'opérateur est appelé %d fois", calls)
	}
}

// Scenario "Route hors de la liste".
func TestARouteOutsideTheRelayedListIsNotRelayed(t *testing.T) {
	op := newFakeOperator(t, jsonAnswer(http.StatusOK, `{}`))
	a, _ := buildRelayDashboard(t, op.srv.URL)
	srv := httptest.NewServer(a.handler)
	t.Cleanup(srv.Close)

	for _, target := range []string{"/api/operator/v2/runs", "/api/operator/v1/runs/r1/x"} {
		t.Run(target, func(t *testing.T) { assertNotRelayed(t, op, srv.URL, "GET", target) })
	}
}

// Scenario "Méthode non relayée".
func TestAMethodOutsideTheRelayedListIsNotRelayed(t *testing.T) {
	op := newFakeOperator(t, jsonAnswer(http.StatusOK, `{}`))
	a, _ := buildRelayDashboard(t, op.srv.URL)
	srv := httptest.NewServer(a.handler)
	t.Cleanup(srv.Close)

	for _, c := range []struct{ method, target string }{
		{"POST", "/api/operator/v1/runs"}, {"DELETE", "/api/operator/v1/runs/r1"}, {"HEAD", "/api/operator/v1/runs"},
	} {
		t.Run(c.method+" "+c.target, func(t *testing.T) { assertNotRelayed(t, op, srv.URL, c.method, c.target) })
	}
}

// Scenario "Jeton d'un run".
func TestTheRelayAnswers401WithoutTheClientToken(t *testing.T) {
	op := newFakeOperator(t, jsonAnswer(http.StatusOK, `{"runs":[]}`))
	a, _ := buildRelayDashboard(t, op.srv.URL)
	srv := httptest.NewServer(a.handler)
	t.Cleanup(srv.Close)

	for _, c := range []struct{ name, token string }{{"without Authorization", ""}, {"with the token of a run", runToken(t)}} {
		t.Run(c.name, func(t *testing.T) {
			resp, body := relayCall(t, "GET", srv.URL+"/api/operator/v1/runs", c.token, nil)
			if resp.StatusCode != http.StatusUnauthorized {
				t.Fatalf("statut %d, attendu 401", resp.StatusCode)
			}
			p := decodeProblem(t, body)
			if p.Code != "unauthorized" || httpapi.ClientTokenTitle == "" || p.Title != httpapi.ClientTokenTitle {
				t.Errorf("problème %+v, attendu unauthorized au titre %q", p, httpapi.ClientTokenTitle)
			}
			if calls, _ := op.received(); calls != 0 {
				t.Errorf("l'opérateur est appelé %d fois", calls)
			}
		})
	}
}

// tokenOfRun is a valid run token, made with the key of the test dashboard.
func runToken(t *testing.T) string {
	t.Helper()
	tokens, err := opapp.NewRunTokens([]byte(strings.Repeat("k", 32)))
	if err != nil {
		t.Fatal(err)
	}
	return tokens.Token("r1")
}

// Scenario "Flux d'événements long".
func TestALongEventStreamOutlivesTheReadTimeoutOfTheServer(t *testing.T) {
	release := make(chan struct{})
	op := newFakeOperator(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/x-ndjson")
		_, _ = io.WriteString(w, `{"line":1}`+"\n")
		w.(http.Flusher).Flush()
		select {
		case <-release:
		case <-r.Context().Done():
			return
		}
		_, _ = io.WriteString(w, `{"line":2}`+"\n")
	})
	a, _ := buildRelayDashboard(t, op.srv.URL)
	srv := httptest.NewUnstartedServer(nil)
	srv.Config = newHTTPServer("", a.handler, 200*time.Millisecond)
	if srv.Config == nil {
		t.Fatal("newHTTPServer rend nil")
	}
	srv.Start()
	t.Cleanup(srv.Close)

	resp, err := http.DefaultClient.Do(relayRequest(t, context.Background(), "GET", srv.URL+"/api/operator/v1/runs/r1/events", relayClientToken, nil))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("statut %d, attendu 200", resp.StatusCode)
	}
	lines := bufio.NewReader(resp.Body)
	first, err := lines.ReadString('\n')
	if err != nil || first != `{"line":1}`+"\n" {
		t.Fatalf("première ligne %q (%v)", first, err)
	}
	time.Sleep(time.Second)
	close(release)
	second, err := lines.ReadString('\n')
	if err != nil || second != `{"line":2}`+"\n" {
		t.Fatalf("seconde ligne %q (%v), le flux s'est arrêté avant", second, err)
	}
	if rest, err := lines.ReadString('\n'); err != io.EOF || rest != "" {
		t.Errorf("fin du flux : %q (%v), attendu io.EOF", rest, err)
	}
}

// Scenario "Client parti pendant un flux".
func TestAClientLeavingAnEventStreamLeavesNoWarningAndNo502(t *testing.T) {
	op := newFakeOperator(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/x-ndjson")
		_, _ = io.WriteString(w, `{"line":1}`+"\n")
		w.(http.Flusher).Flush()
		<-r.Context().Done()
	})
	a, journal := buildRelayDashboard(t, op.srv.URL)
	var mu sync.Mutex
	var statuses []int
	served := make(chan struct{}, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer func() { served <- struct{}{} }()
		a.handler.ServeHTTP(statusWriter{ResponseWriter: w, mu: &mu, statuses: &statuses}, r)
	}))
	t.Cleanup(srv.Close)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	resp, err := http.DefaultClient.Do(relayRequest(t, ctx, "GET", srv.URL+"/api/operator/v1/runs/r1/events", relayClientToken, nil))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("statut %d, attendu 200", resp.StatusCode)
	}
	if first, err := bufio.NewReader(resp.Body).ReadString('\n'); err != nil {
		t.Fatalf("première ligne %q (%v)", first, err)
	}
	cancel()
	select {
	case <-served:
	case <-time.After(5 * time.Second):
		t.Fatal("le tableau de bord sert encore la requête 5 s après le départ du client")
	}
	if log := journal.String(); strings.Contains(log, "level=WARN") {
		t.Errorf("le journal porte un avertissement :\n%s", log)
	}
	mu.Lock()
	defer mu.Unlock()
	for _, s := range statuses {
		if s == http.StatusBadGateway {
			t.Errorf("le tableau de bord écrit un 502 : %v", statuses)
		}
	}
}

// Scenario "Opérateur injoignable".
func TestAClosedOperatorGives502OperatorUnreachable(t *testing.T) {
	op := newFakeOperator(t, jsonAnswer(http.StatusOK, `{}`))
	operatorURL := op.srv.URL
	op.srv.Close()
	a, journal := buildRelayDashboard(t, operatorURL)
	srv := httptest.NewServer(a.handler)
	t.Cleanup(srv.Close)

	resp, body := relayCall(t, "GET", srv.URL+"/api/operator/v1/runs", relayClientToken, nil)
	if resp.StatusCode != http.StatusBadGateway {
		t.Fatalf("statut %d, attendu 502", resp.StatusCode)
	}
	if p := decodeProblem(t, body); p.Code != "operator_unreachable" {
		t.Errorf("code %q, attendu operator_unreachable", p.Code)
	}
	host := strings.TrimPrefix(operatorURL, "http://")
	if strings.Contains(string(body), host) {
		t.Errorf("le corps porte l'adresse de l'opérateur %s : %s", host, body)
	}
	if !strings.Contains(journal.String(), "level=WARN") {
		t.Errorf("le journal ne porte aucun avertissement :\n%s", journal.String())
	}
}

// Scenario "Opérateur qui répond 401 au tableau de bord".
func TestA401OfTheOperatorBecomes502OperatorUnauthorized(t *testing.T) {
	op := newFakeOperator(t, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("X-Operator", "1")
		jsonAnswer(http.StatusUnauthorized, `{"code":"unauthorized","title":"Missing or invalid token"}`)(w, nil)
	})
	a, _ := buildRelayDashboard(t, op.srv.URL)
	srv := httptest.NewServer(a.handler)
	t.Cleanup(srv.Close)

	resp, body := relayCall(t, "GET", srv.URL+"/api/operator/v1/runs", relayClientToken, nil)
	if resp.StatusCode != http.StatusBadGateway {
		t.Fatalf("statut %d, attendu 502", resp.StatusCode)
	}
	p := decodeProblem(t, body)
	if p.Code != "operator_unauthorized" || p.Title != "Operator returned 401 to the dashboard" {
		t.Errorf("problème %+v, attendu operator_unauthorized au titre Operator returned 401 to the dashboard", p)
	}
	if ct := resp.Header.Get("Content-Type"); ct != "application/problem+json" {
		t.Errorf("Content-Type %q, attendu application/problem+json", ct)
	}
	if v := resp.Header.Get("X-Operator"); v != "" {
		t.Errorf("l'en-tête X-Operator de l'opérateur reste : %q", v)
	}
	if n, err := strconv.Atoi(resp.Header.Get("Content-Length")); err != nil || n != len(body) {
		t.Errorf("Content-Length %q, attendu %d", resp.Header.Get("Content-Length"), len(body))
	}
}

// Scenario "Opérateur qui répond 401 au tableau de bord": the other refusals of the operator pass unchanged.
func TestTheOtherRefusalsOfTheOperatorPassUnchanged(t *testing.T) {
	for _, c := range []struct {
		status int
		body   string
	}{
		{http.StatusForbidden, `{"code":"forbidden"}`},
		{http.StatusNotFound, `{"code":"run_unknown"}`},
	} {
		t.Run(strconv.Itoa(c.status), func(t *testing.T) {
			op := newFakeOperator(t, jsonAnswer(c.status, c.body))
			a, _ := buildRelayDashboard(t, op.srv.URL)
			srv := httptest.NewServer(a.handler)
			t.Cleanup(srv.Close)

			resp, body := relayCall(t, "GET", srv.URL+"/api/operator/v1/runs/r1", relayClientToken, nil)
			if resp.StatusCode != c.status || string(body) != c.body || resp.Header.Get("Content-Type") != "application/json" {
				t.Errorf("le client reçoit %d %q (%s), attendu %d %q", resp.StatusCode, body, resp.Header.Get("Content-Type"), c.status, c.body)
			}
		})
	}
}

// Scenario "Adresse posée par le client".
func TestARelayedCancelLogsTheConnectionAddressAndNotXForwardedFor(t *testing.T) {
	op := newFakeOperator(t, jsonAnswer(http.StatusAccepted, `{"id":"r1"}`))
	a, journal := buildRelayDashboard(t, op.srv.URL)
	srv := httptest.NewServer(a.handler)
	t.Cleanup(srv.Close)

	var clientAddr string
	trace := &httptrace.ClientTrace{GotConn: func(info httptrace.GotConnInfo) { clientAddr = info.Conn.LocalAddr().String() }}
	req := relayRequest(t, httptrace.WithClientTrace(context.Background(), trace), "POST", srv.URL+"/api/operator/v1/runs/r1/cancel",
		relayClientToken, http.Header{"X-Forwarded-For": {"203.0.113.9"}})
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()

	log := journal.String()
	if clientAddr == "" || !strings.Contains(log, clientAddr) {
		t.Errorf("le journal ne porte pas l'adresse de la connexion %q :\n%s", clientAddr, log)
	}
	if strings.Contains(log, "203.0.113.9") {
		t.Errorf("le journal porte l'adresse de X-Forwarded-For :\n%s", log)
	}
}

// Scenario "Flux d'événements long": the relay transport has no overall timeout, unlike the 15 s client of the operator.
func TestTheRelayTransportHasNoOverallTimeout(t *testing.T) {
	op := newFakeOperator(t, jsonAnswer(http.StatusOK, `{"runs":[]}`))
	base, err := url.Parse(op.srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	tlsConfig := &tls.Config{MinVersion: tls.VersionTLS12}
	h, transport := newRelay(base, []byte("operator-secret"), tlsConfig, slog.New(slog.DiscardHandler))
	if h == nil || transport == nil {
		t.Fatalf("newRelay rend le handler %v et le transport %v", h, transport)
	}
	if transport.ResponseHeaderTimeout != 30*time.Second {
		t.Errorf("ResponseHeaderTimeout %v, attendu 30s", transport.ResponseHeaderTimeout)
	}
	if transport.TLSClientConfig != tlsConfig {
		t.Errorf("TLSClientConfig n'est pas la configuration passée")
	}
	used := false
	transport.Proxy = func(*http.Request) (*url.URL, error) { used = true; return nil, nil }

	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("GET", "/api/operator/v1/runs", nil))
	if calls, _ := op.received(); rec.Code != http.StatusOK || calls != 1 || !used {
		t.Errorf("statut %d, %d appels de l'opérateur, transport rendu employé : %v", rec.Code, calls, used)
	}
}

// Scenario "Essai à blanc relayé".
func TestARelayedStackCheckReachesTheOperatorWithItsBodyAndTokenWithoutTheClientToken(t *testing.T) {
	op := newFakeOperator(t, jsonAnswer(http.StatusOK, `{"accepted":true,"warnings":[]}`))
	a, _ := buildRelayDashboard(t, op.srv.URL)
	srv := httptest.NewServer(a.handler)
	t.Cleanup(srv.Close)

	sent := []byte(`{"stack":{"services":{"db":{"image":"postgres:17"}}},"project":"p"}` + "\n")
	req, err := http.NewRequest("POST", srv.URL+"/api/operator/v1/stacks/check", bytes.NewReader(sent))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+relayClientToken)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()

	calls, got := op.received()
	if calls != 1 {
		t.Fatalf("appels de l'opérateur : %d, attendu 1 (statut %d, corps %q)", calls, resp.StatusCode, body)
	}
	if got.method != "POST" || got.path != "/v1/stacks/check" {
		t.Errorf("l'opérateur reçoit %s %s, attendu POST /v1/stacks/check", got.method, got.path)
	}
	if !bytes.Equal(got.body, sent) {
		t.Errorf("corps reçu par l'opérateur %q, attendu %q", got.body, sent)
	}
	if auth := got.header.Get("Authorization"); auth != "Bearer operator-secret" {
		t.Errorf("Authorization reçu par l'opérateur : %q, attendu le jeton de l'opérateur", auth)
	}
	for _, values := range got.header {
		for _, v := range values {
			if strings.Contains(v, relayClientToken) {
				t.Errorf("l'opérateur reçoit le jeton client dans un en-tête : %q", v)
			}
		}
	}
	if resp.StatusCode != http.StatusOK || string(body) != `{"accepted":true,"warnings":[]}` {
		t.Errorf("le client reçoit %d %q, attendu la réponse de l'opérateur", resp.StatusCode, body)
	}
}

// Scenarios "Route hors de la liste" and "Méthode non relayée", around the stack check route.
func TestARouteNextToTheStackCheckIsNotRelayed(t *testing.T) {
	op := newFakeOperator(t, jsonAnswer(http.StatusOK, `{}`))
	a, _ := buildRelayDashboard(t, op.srv.URL)
	srv := httptest.NewServer(a.handler)
	t.Cleanup(srv.Close)

	const detail = "The dashboard relays only the list, read, cancel, events, usage and stack check routes of the operator."
	for _, c := range []struct{ method, target string }{
		{"GET", "/api/operator/v1/stacks/check"}, {"POST", "/api/operator/v1/stacks/check/x"},
	} {
		t.Run(c.method+" "+c.target, func(t *testing.T) {
			assertNotRelayed(t, op, srv.URL, c.method, c.target)
			_, body := relayCall(t, c.method, srv.URL+c.target, relayClientToken, nil)
			if p := decodeProblem(t, body); p.Detail != detail {
				t.Errorf("détail %q, attendu %q", p.Detail, detail)
			}
		})
	}
}

// Scenario "Jeton absent", on the stack check route.
func TestTheStackCheckRouteAnswers401WithoutTheClientToken(t *testing.T) {
	op := newFakeOperator(t, jsonAnswer(http.StatusOK, `{"accepted":true}`))
	a, _ := buildRelayDashboard(t, op.srv.URL)
	srv := httptest.NewServer(a.handler)
	t.Cleanup(srv.Close)

	resp, body := relayCall(t, "POST", srv.URL+"/api/operator/v1/stacks/check", "", nil)
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("statut %d, attendu 401", resp.StatusCode)
	}
	if p := decodeProblem(t, body); p.Code != "unauthorized" || p.Title != httpapi.ClientTokenTitle {
		t.Errorf("problème %+v, attendu unauthorized au titre %q", p, httpapi.ClientTokenTitle)
	}
	if calls, _ := op.received(); calls != 0 {
		t.Errorf("l'opérateur est appelé %d fois", calls)
	}
}

// Scenario "Question and answer": the conversation route belongs to the projects API, not to the relay.
func TestConversationRouteIsNotRelayedToTheOperator(t *testing.T) {
	op := newFakeOperator(t, jsonAnswer(http.StatusOK, `{}`))
	a, _ := buildRelayDashboard(t, op.srv.URL)
	srv := httptest.NewServer(a.handler)
	t.Cleanup(srv.Close)

	resp, body := relayCall(t, "GET", srv.URL+"/api/runs/r1/conversation", "", nil)
	var c struct {
		Entries *[]json.RawMessage `json:"entries"`
	}
	if resp.StatusCode != http.StatusOK || json.Unmarshal(body, &c) != nil || c.Entries == nil || len(*c.Entries) != 0 {
		t.Errorf("statut %d, corps %q, attendu 200 et une conversation sans entrée", resp.StatusCode, body)
	}
	if calls, _ := op.received(); calls != 0 {
		t.Errorf("l'opérateur est appelé %d fois", calls)
	}
}
