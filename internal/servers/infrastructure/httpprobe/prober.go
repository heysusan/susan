// Package httpprobe is the driven adapter that checks whether an address answers like an awf serve.
//
// The address is typed by a person, so the probe is deliberately narrow: one GET of the executions list, a short
// timeout, no redirect followed, no proxy, a bounded read of the body, and nothing of what the remote sent
// (body, headers, error text) leaves this package: the caller only gets a Probe.
package httpprobe

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"strings"
	"time"

	"github.com/gplanchat/susan/internal/servers/application"
	"github.com/gplanchat/susan/internal/servers/domain"
)

const (
	// executionsPath is the route of awf serve that lists executions; it exists in every version of its API.
	executionsPath = "/api/executions"
	maxBody        = 1 << 20
)

type Prober struct {
	client  *http.Client
	timeout time.Duration
}

// Option configures a Prober.
type Option func(*config)

type config struct{ tls *tls.Config }

// WithTLS sets the TLS configuration of the probe: the client certificate and the authorities it trusts. It also
// makes the probe refuse http addresses, as the runs adapter does, so that no server is checked in clear text.
func WithTLS(cfg *tls.Config) Option { return func(c *config) { c.tls = cfg } }

func New(timeout time.Duration, opts ...Option) *Prober {
	var c config
	for _, o := range opts {
		o(&c)
	}
	var transport http.RoundTripper = &http.Transport{Proxy: nil, DisableKeepAlives: true, TLSClientConfig: c.tls}
	if c.tls != nil {
		transport = httpsOnly{next: transport}
	}
	return &Prober{
		timeout: timeout,
		client: &http.Client{
			// A redirect could send the probe to another host than the one that was registered.
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
			Transport:     transport,
		},
	}
}

// plaintextRefused is the error of a request that was not sent because the address is http while TLS is configured.
type plaintextRefused struct{}

func (plaintextRefused) Error() string { return "The address is http while TLS is configured." }

type httpsOnly struct{ next http.RoundTripper }

func (h httpsOnly) RoundTrip(req *http.Request) (*http.Response, error) {
	if req.URL.Scheme != "https" {
		return nil, plaintextRefused{}
	}
	return h.next.RoundTrip(req)
}

func (p *Prober) Probe(ctx context.Context, address domain.Address) application.Probe {
	ctx, cancel := context.WithTimeout(ctx, p.timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, address.String()+executionsPath, nil)
	if err != nil {
		return application.Probe{Reason: application.ReasonRefused}
	}
	req.Header.Set("Accept", "application/json")
	resp, err := p.client.Do(req)
	if err != nil {
		return application.Probe{Reason: reasonOf(err)}
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return application.Probe{Reason: application.ReasonNotAWF}
	}
	// awf serve wraps its answers: {"body": {"executions": [...]}} (ListExecutionsOutputBody in its contract).
	var answer struct {
		Body *struct {
			Executions json.RawMessage `json:"executions"`
		} `json:"body"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, maxBody)).Decode(&answer); err != nil {
		if isTimeout(err) {
			return application.Probe{Reason: application.ReasonTimeout}
		}
		return application.Probe{Reason: application.ReasonNotAWF}
	}
	if answer.Body == nil || answer.Body.Executions == nil {
		return application.Probe{Reason: application.ReasonNotAWF}
	}
	return application.Probe{Reachable: true}
}

// httpToHTTPS is the text net/http gives when an https address answers in clear text: the error has no type.
// ponytail: matched on the text of the standard library; a typed check if net/http ever exports one.
const httpToHTTPS = "server gave HTTP response to HTTPS client"

func reasonOf(err error) application.Reason {
	var (
		plaintext plaintextRefused
		verify    *tls.CertificateVerificationError
		unknownCA x509.UnknownAuthorityError
		hostname  x509.HostnameError
		record    tls.RecordHeaderError
		network   *net.OpError
	)
	switch {
	case errors.As(err, &plaintext):
		return application.ReasonPlaintext
	// A certificate that is not trusted or does not cover the name, a server that does not speak TLS at all, or an
	// https address that answers in clear text.
	case errors.As(err, &verify), errors.As(err, &unknownCA), errors.As(err, &hostname), errors.As(err, &record), strings.Contains(err.Error(), httpToHTTPS):
		return application.ReasonTLS
	// An alert sent by the server, such as "certificate required" or "bad certificate" when it rejects the client's:
	// only TLS has a "remote error".
	case errors.As(err, &network) && network.Op == "remote error":
		return application.ReasonTLS
	case isTimeout(err):
		return application.ReasonTimeout
	}
	return application.ReasonRefused
}

func isTimeout(err error) bool {
	var network net.Error
	return errors.Is(err, context.DeadlineExceeded) || (errors.As(err, &network) && network.Timeout())
}
