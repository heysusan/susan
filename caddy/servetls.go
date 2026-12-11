package nexusdashboard

import (
	"crypto/tls"
	"crypto/x509"
	"os"
)

// ServeTLS holds the paths of the files that secure the connections to the awf serve servers. awf serve speaks plain
// http: the mutual TLS is carried by a proxy in front of it, which asks for the client certificate. The paths are
// read when Caddy loads its configuration, never typed in the dashboard, and the private key is never copied.
type ServeTLS struct {
	// CA is the PEM file of the authorities that sign the certificates of the servers. Without it, the system's.
	CA string `json:"ca,omitempty"`
	// ClientCert and ClientKey are the PEM files of the certificate the dashboard presents. Both or neither.
	ClientCert string `json:"client_cert,omitempty"`
	ClientKey  string `json:"client_key,omitempty"`
}

func (s *ServeTLS) validate() error {
	switch {
	case s == nil:
		return nil
	case (s.ClientCert == "") != (s.ClientKey == ""):
		return errTLSHalfPair
	case s.CA == "" && s.ClientCert == "":
		return errTLSEmpty
	}
	return nil
}

// config builds the TLS configuration once. A certificate that is renewed on disk is picked up by reloading Caddy.
// ponytail: loaded at provisioning; per-connection reloading (GetClientCertificate) if rotation without a reload matters.
func (s *ServeTLS) config() (*tls.Config, error) {
	if s == nil {
		return nil, nil
	}
	// TLS 1.3 at least: in Go only 1.3 carries the hybrid post-quantum key exchange (X25519MLKEM768).
	cfg := &tls.Config{MinVersion: tls.VersionTLS13}
	if s.CA != "" {
		pem, err := os.ReadFile(s.CA)
		if err != nil {
			return nil, &TLSFileError{Directive: "ca", Path: s.CA, Cause: err}
		}
		pool := x509.NewCertPool()
		if !pool.AppendCertsFromPEM(pem) {
			return nil, &TLSFileError{Directive: "ca", Path: s.CA, Cause: errNoCertificate}
		}
		cfg.RootCAs = pool
	}
	if s.ClientCert != "" {
		pair, err := tls.LoadX509KeyPair(s.ClientCert, s.ClientKey)
		if err != nil {
			return nil, &TLSFileError{Directive: "client_cert", Path: s.ClientCert, Cause: err}
		}
		cfg.Certificates = []tls.Certificate{pair}
	}
	return cfg, nil
}
