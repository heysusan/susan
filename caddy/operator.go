package nexusdashboard

import (
	"crypto/tls"
	"crypto/x509"
	"os"
	"strings"
)

// Operator declares the workflow operator whose runs the dashboard shows. The token is read from a file, never typed
// in the configuration, and the source sends it over https only. Without this block the source does not exist.
type Operator struct {
	// Address is the https address of the operator API, for example https://operator.example:8443.
	Address string `json:"address,omitempty"`
	// TokenFile holds the bearer token of the operator; it is read again at each synchronization.
	TokenFile string `json:"token_file,omitempty"`
	// CA is the PEM file of the authorities that sign the certificate of the operator. Without it, the system's.
	CA string `json:"ca,omitempty"`
}

func (o *Operator) validate() error {
	switch {
	case o == nil:
		return nil
	case o.Address == "":
		return errOperatorNoAddress
	case !strings.HasPrefix(o.Address, "https://"):
		return errOperatorPlaintext
	case o.TokenFile == "":
		return errOperatorNoTokenFile
	}
	return nil
}

// check reads the files once at loading, so that a missing token stops the configuration instead of failing at each
// synchronization. It returns the TLS configuration of the connection: TLS 1.3 at least, the only version that carries
// the hybrid post-quantum key exchange in Go, and the system's authorities when no CA is given.
func (o *Operator) check() (*tls.Config, error) {
	if _, err := os.Stat(o.TokenFile); err != nil {
		return nil, &OperatorFileError{Directive: "token_file", Path: o.TokenFile, Cause: err}
	}
	cfg := &tls.Config{MinVersion: tls.VersionTLS13}
	if o.CA == "" {
		return cfg, nil
	}
	pem, err := os.ReadFile(o.CA)
	if err != nil {
		return nil, &OperatorFileError{Directive: "ca", Path: o.CA, Cause: err}
	}
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(pem) {
		return nil, &OperatorFileError{Directive: "ca", Path: o.CA, Cause: errNoCertificate}
	}
	cfg.RootCAs = pool
	return cfg, nil
}
