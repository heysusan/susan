package controlplane

import (
	"crypto/tls"
	"crypto/x509"
	"os"
)

// TLSError reports a certificate, a key or an authority that cannot be loaded. The cause is chained; the paths stay out
// of the message.
type TLSError struct{ Err error }

func (*TLSError) Error() string {
	return "The certificate, the key or the authority of the control plane cannot be loaded."
}
func (e *TLSError) Unwrap() error { return e.Err }

// ServerTLS is the configuration of the control plane: it shows its certificate and requires a client certificate that
// the authority signed. An agent opens the connection and no port of a pod listens.
func ServerTLS(certFile, keyFile, caFile string) (*tls.Config, error) {
	pair, err := tls.LoadX509KeyPair(certFile, keyFile)
	if err != nil {
		return nil, &TLSError{Err: err}
	}
	ca, err := os.ReadFile(caFile)
	if err != nil {
		return nil, &TLSError{Err: err}
	}
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(ca) {
		return nil, &TLSError{Err: errNoCertificate}
	}
	return &tls.Config{
		Certificates: []tls.Certificate{pair}, ClientCAs: pool, ClientAuth: tls.RequireAndVerifyClientCert, MinVersion: tls.VersionTLS13,
	}, nil
}

var errNoCertificate = &noCertificateError{}

type noCertificateError struct{}

func (*noCertificateError) Error() string { return "no certificate in the authority file" }
