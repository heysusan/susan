package controlplane_test

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"io"
	"math/big"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gplanchat/susan/internal/operator/infrastructure/controlplane"
)

type authority struct {
	cert *x509.Certificate
	key  *ecdsa.PrivateKey
	pem  []byte
}

func newAuthority(t *testing.T, name string) authority {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: name}, NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour),
		IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	cert, _ := x509.ParseCertificate(der)
	return authority{cert: cert, key: key, pem: pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})}
}

// issue makes a certificate signed by the authority and returns it as PEM files in dir.
func (a authority) issue(t *testing.T, dir, name string, usage x509.ExtKeyUsage) (certFile, keyFile string) {
	t.Helper()
	key, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(time.Now().UnixNano()), Subject: pkix.Name{CommonName: name}, DNSNames: []string{"plane.test"},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour), ExtKeyUsage: []x509.ExtKeyUsage{usage},
		KeyUsage: x509.KeyUsageDigitalSignature,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, a.cert, &key.PublicKey, a.key)
	if err != nil {
		t.Fatal(err)
	}
	keyDER, _ := x509.MarshalECPrivateKey(key)
	certFile, keyFile = filepath.Join(dir, name+".crt"), filepath.Join(dir, name+".key")
	_ = os.WriteFile(certFile, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0o600)
	_ = os.WriteFile(keyFile, pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER}), 0o600)
	return certFile, keyFile
}

// handshake runs a TLS handshake between the server configuration and a client with the given certificate.
func handshake(t *testing.T, server *tls.Config, client *tls.Config) (serverErr, clientErr error) {
	t.Helper()
	a, b := net.Pipe()
	done := make(chan error, 1)
	go func() {
		s := tls.Server(a, server)
		err := s.Handshake()
		_ = a.Close()
		done <- err
	}()
	c := tls.Client(b, client)
	clientErr = c.Handshake()
	if clientErr == nil {
		// TLS 1.3 reports a refused client certificate on the first read.
		_ = b.SetReadDeadline(time.Now().Add(time.Second))
		_, clientErr = c.Read(make([]byte, 1))
		if errors.Is(clientErr, os.ErrDeadlineExceeded) || errors.Is(clientErr, io.EOF) { // the server closed after the handshake
			clientErr = nil
		}
	}
	_ = b.Close()
	return <-done, clientErr
}

func TestTheServerAcceptsAClientCertificateSignedByTheAuthority(t *testing.T) {
	ca := newAuthority(t, "agents")
	dir := t.TempDir()
	caFile := filepath.Join(dir, "ca.crt")
	_ = os.WriteFile(caFile, ca.pem, 0o600)
	serverCert, serverKey := ca.issue(t, dir, "server", x509.ExtKeyUsageServerAuth)
	clientCert, clientKey := ca.issue(t, dir, "agent", x509.ExtKeyUsageClientAuth)
	server, err := controlplane.ServerTLS(serverCert, serverKey, caFile)
	if err != nil {
		t.Fatal(err)
	}
	pair, _ := tls.LoadX509KeyPair(clientCert, clientKey)
	roots := x509.NewCertPool()
	roots.AppendCertsFromPEM(ca.pem)

	serverErr, clientErr := handshake(t, server, &tls.Config{Certificates: []tls.Certificate{pair}, RootCAs: roots, ServerName: "plane.test"})

	if serverErr != nil || clientErr != nil {
		t.Errorf("server: %v, client: %v", serverErr, clientErr)
	}
}

func TestTheServerRefusesAClientWithoutACertificateOrWithOneFromAnotherAuthority(t *testing.T) {
	ca, other := newAuthority(t, "agents"), newAuthority(t, "intruders")
	dir := t.TempDir()
	caFile := filepath.Join(dir, "ca.crt")
	_ = os.WriteFile(caFile, ca.pem, 0o600)
	serverCert, serverKey := ca.issue(t, dir, "server", x509.ExtKeyUsageServerAuth)
	foreignCert, foreignKey := other.issue(t, dir, "foreign", x509.ExtKeyUsageClientAuth)
	server, err := controlplane.ServerTLS(serverCert, serverKey, caFile)
	if err != nil {
		t.Fatal(err)
	}
	roots := x509.NewCertPool()
	roots.AppendCertsFromPEM(ca.pem)
	foreign, _ := tls.LoadX509KeyPair(foreignCert, foreignKey)

	for name, client := range map[string]*tls.Config{
		"no certificate":      {RootCAs: roots, ServerName: "plane.test"},
		"another authority's": {Certificates: []tls.Certificate{foreign}, RootCAs: roots, ServerName: "plane.test"},
	} {
		serverErr, _ := handshake(t, server, client)
		if serverErr == nil {
			t.Errorf("%s: the server accepted the client", name)
		}
	}
}

func TestAnUnreadableCertificateOrAuthorityIsATLSErrorWithoutItsPath(t *testing.T) {
	dir := t.TempDir()
	missing := filepath.Join(dir, "absent")
	garbage := filepath.Join(dir, "ca.crt")
	_ = os.WriteFile(garbage, []byte("not a certificate"), 0o600)
	ca := newAuthority(t, "agents")
	cert, key := ca.issue(t, dir, "server", x509.ExtKeyUsageServerAuth)

	for name, files := range map[string][3]string{"certificate": {missing, missing, garbage}, "authority": {cert, key, garbage}, "absent authority": {cert, key, missing}} {
		_, err := controlplane.ServerTLS(files[0], files[1], files[2])

		var failed *controlplane.TLSError
		if !errors.As(err, &failed) || errors.Unwrap(err) == nil || len(err.Error()) == 0 || strings.Contains(err.Error(), dir) {
			t.Errorf("%s: got %v", name, err)
		}
	}
}
