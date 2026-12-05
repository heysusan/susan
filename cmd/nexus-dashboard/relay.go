package main

import (
	"context"
	"crypto/tls"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httputil"
	"net/url"
	"strings"
	"time"
)

const relayPrefix = "/api/operator"

// relayRoute is one of the six operator routes that the relay passes (design D3).
type relayRoute int

const (
	routeList relayRoute = iota + 1
	routeGet
	routeCancel
	routeEvents
	routeUsage
	routeStackCheck
)

// relayedRoute matches the method, as is (HEAD is not GET), and the path against the six relayed routes. id is the run of
// the path, a non-empty segment without /.
func relayedRoute(method, path string) (route relayRoute, id string, ok bool) {
	rest, found := strings.CutPrefix(path, relayPrefix+"/v1/")
	if !found {
		return 0, "", false
	}
	switch {
	case method == http.MethodGet && rest == "runs":
		return routeList, "", true
	case method == http.MethodGet && rest == "usage":
		return routeUsage, "", true
	case method == http.MethodPost && rest == "stacks/check":
		return routeStackCheck, "", true
	}
	runPath, found := strings.CutPrefix(rest, "runs/")
	if !found {
		return 0, "", false
	}
	id, action, _ := strings.Cut(runPath, "/")
	if id == "" {
		return 0, "", false
	}
	switch {
	case method == http.MethodGet && runPath == id:
		return routeGet, id, true
	case method == http.MethodPost && action == "cancel":
		return routeCancel, id, true
	case method == http.MethodGet && action == "events":
		return routeEvents, id, true
	}
	return 0, "", false
}

// newRelay relays the six operator routes of design D3 to base, with the API token of the operator. The returned transport
// is the one of the proxy: it has no overall timeout, so that the event stream of a run lasts as long as the run.
func newRelay(base *url.URL, operatorToken []byte, operatorTLS *tls.Config, log *slog.Logger) (http.Handler, *http.Transport) {
	transport := &http.Transport{TLSClientConfig: operatorTLS, ResponseHeaderTimeout: 30 * time.Second}
	bearer := "Bearer " + string(operatorToken)
	proxy := &httputil.ReverseProxy{
		Transport:     transport,
		FlushInterval: -1,
		Rewrite: func(pr *httputil.ProxyRequest) {
			pr.Out.URL.Path = strings.TrimPrefix(pr.In.URL.Path, relayPrefix)
			if pr.In.URL.RawPath != "" {
				pr.Out.URL.RawPath = strings.TrimPrefix(pr.In.URL.RawPath, relayPrefix)
			}
			pr.SetURL(base)
			pr.Out.Header.Del("Cookie")
			pr.Out.Header.Set("Authorization", bearer)
		},
		ErrorHandler: func(w http.ResponseWriter, r *http.Request, err error) {
			if errors.Is(err, context.Canceled) || r.Context().Err() != nil {
				log.Debug("the client left a relayed request", "cause", err)
				return
			}
			log.Warn("the operator cannot be reached", "cause", err)
			writeProblem(w, http.StatusBadGateway, "operator_unreachable", operatorUnreachableTitle, operatorUnreachableDetail)
		},
		ModifyResponse: func(resp *http.Response) error {
			if resp.StatusCode != http.StatusUnauthorized {
				return nil
			}
			log.Warn("the operator returned 401 to the API token of the dashboard")
			_ = resp.Body.Close()
			*resp = *problemResponse(resp.Request, http.StatusBadGateway, "operator_unauthorized", operatorUnauthorizedTitle, operatorUnauthorizedDetail)
			return nil
		},
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		route, id, ok := relayedRoute(r.Method, r.URL.Path)
		if !ok {
			writeProblem(w, http.StatusNotFound, "route_not_relayed", routeNotRelayedTitle, routeNotRelayedDetail)
			return
		}
		switch route {
		case routeEvents:
			// ponytail: a writer without deadlines (a recorder) has nothing to lift.
			_ = http.NewResponseController(w).SetReadDeadline(time.Time{})
		case routeCancel:
			log.Info("a cancel is relayed to the operator", "run", id, "client", r.RemoteAddr)
		}
		proxy.ServeHTTP(w, r)
	}), transport
}
