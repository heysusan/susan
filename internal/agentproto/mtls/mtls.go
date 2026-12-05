// Package mtls prepares the client side of the mutual TLS that protects a flow to nexus-operator. nexus-collector uses
// it, and nexus-agent when it speaks to the operator without a collector.
package mtls

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"net"
	"os"
	"sync"

	"google.golang.org/grpc/credentials"
)

// TLSConfigError signale un certificat, une clé ou une autorité de confiance inutilisables. Reason est stable.
type TLSConfigError struct {
	Reason string
	Cause  error
}

func (e *TLSConfigError) Error() string {
	return "la configuration TLS du flux vers l'opérateur est inutilisable"
}
func (e *TLSConfigError) Unwrap() error { return e.Cause }

// LoadTLS construit la configuration TLS du client : son certificat et sa clé (l'identité du pod) et l'autorité qui signe
// l'opérateur.
func LoadTLS(certFile, keyFile, caFile string) (*tls.Config, error) {
	pair, err := tls.LoadX509KeyPair(certFile, keyFile)
	if err != nil {
		return nil, &TLSConfigError{Reason: "keypair", Cause: err}
	}
	pem, err := os.ReadFile(caFile) // #nosec G304 -- chemin fourni par la configuration du client
	if err != nil {
		return nil, &TLSConfigError{Reason: "ca-unreadable", Cause: err}
	}
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(pem) {
		return nil, &TLSConfigError{Reason: "ca-invalid"}
	}
	return &tls.Config{Certificates: []tls.Certificate{pair}, RootCAs: pool, MinVersion: tls.VersionTLS13}, nil
}

// Credentials retient l'erreur de certificat de la poignée de main : gRPC ne rend qu'un « Unavailable » générique, qui ne
// distingue pas un opérateur éteint d'un opérateur dont le certificat n'est pas reconnu.
type Credentials struct {
	credentials.TransportCredentials
	mu      sync.Mutex
	certErr error
}

func New(config *tls.Config) *Credentials {
	return &Credentials{TransportCredentials: credentials.NewTLS(config)}
}

func (c *Credentials) ClientHandshake(ctx context.Context, authority string, conn net.Conn) (net.Conn, credentials.AuthInfo, error) {
	out, info, err := c.TransportCredentials.ClientHandshake(ctx, authority, conn)
	var unknown x509.UnknownAuthorityError
	var invalid x509.CertificateInvalidError
	var host x509.HostnameError
	if errors.As(err, &unknown) || errors.As(err, &invalid) || errors.As(err, &host) {
		c.mu.Lock()
		c.certErr = err
		c.mu.Unlock()
	}
	return out, info, err
}

// Take rend l'erreur de certificat de la dernière poignée de main, nil quand il n'y en a pas, et l'oublie.
func (c *Credentials) Take() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	err := c.certErr
	c.certErr = nil
	return err
}
