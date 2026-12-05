package nexusdashboard

// A message names the directive and what it expects, and does not change from one call to the next:
// it is the text a person reads in `caddy validate`.

type MissingDirectiveError struct {
	Directive string
	message   string
}

func (e *MissingDirectiveError) Error() string { return e.message }

type InvalidDirectiveError struct {
	Directive string
	message   string
}

func (e *InvalidDirectiveError) Error() string { return e.message }

// TLSFileError means a file named in serve_tls could not be read or is not what the directive expects.
// The file and the cause are in the fields; the message does not change.
type TLSFileError struct {
	Directive string
	Path      string
	Cause     error
}

func (*TLSFileError) Error() string {
	return "A file named in serve_tls could not be loaded: check that it exists, that Caddy can read it, and that it is a PEM file."
}
func (e *TLSFileError) Unwrap() error { return e.Cause }

// OperatorFileError means a file named in operator could not be read or is not what the directive expects.
// The file and the cause are in the fields; the message does not change.
type OperatorFileError struct {
	Directive string
	Path      string
	Cause     error
}

func (*OperatorFileError) Error() string {
	return "A file named in operator could not be loaded: for token_file, create the file with the bearer token of the operator; for ca, give a readable PEM file."
}
func (e *OperatorFileError) Unwrap() error { return e.Cause }

// OTLPListenError means the address of otlp_listen could not be opened. The address and the cause are in the
// fields; the message does not change.
type OTLPListenError struct {
	Address string
	Cause   error
}

func (*OTLPListenError) Error() string {
	return "The otlp_listen address could not be opened: check that nothing else uses it, or give another address, for example 127.0.0.1:4317."
}
func (e *OTLPListenError) Unwrap() error { return e.Cause }

var (
	errNoStatesDir = &MissingDirectiveError{Directive: "states_dir",
		message: "The states_dir directive is required: give the path of the AWF states folder."}
	errNoHubURL = &MissingDirectiveError{Directive: "mercure_hub_url",
		message: "The mercure_hub_url directive is required: give the URL of the Mercure hub, for example http://localhost:2019/.well-known/mercure."}
	errNoSecret = &MissingDirectiveError{Directive: "mercure_publisher_secret",
		message: "The mercure_publisher_secret directive is required: give the publisher secret of the Mercure hub."}
	errBadInterval = &InvalidDirectiveError{Directive: "poll_interval",
		message: "The poll_interval directive must be a positive duration, for example 2s."}
	errTLSHalfPair = &InvalidDirectiveError{Directive: "serve_tls",
		message: "The serve_tls directive needs client_cert and client_key together: give both, or neither."}
	errTLSEmpty = &InvalidDirectiveError{Directive: "serve_tls",
		message: "The serve_tls directive is empty: give ca, or client_cert with client_key."}
	errOperatorNoAddress = &MissingDirectiveError{Directive: "operator",
		message: "The operator block needs an address: give the https address of the operator, for example https://operator.example:8443."}
	errOperatorPlaintext = &InvalidDirectiveError{Directive: "operator",
		message: "The operator address must start with https://: the token is never sent in clear text."}
	errOperatorNoTokenFile = &MissingDirectiveError{Directive: "operator",
		message: "The operator block needs a token_file: give the path of the file that holds the bearer token of the operator."}
	errOTLPBadAddress = &InvalidDirectiveError{Directive: "otlp_listen",
		message: "The otlp_listen directive must be a host and a port, for example 127.0.0.1:4317."}
	errOTLPRetentionAlone = &InvalidDirectiveError{Directive: "otlp_trace_retention",
		message: "The otlp_trace_retention directive needs otlp_listen: give the address of the receiver, or remove it."}
	errOTLPMaxAlone = &InvalidDirectiveError{Directive: "otlp_max_traces",
		message: "The otlp_max_traces directive needs otlp_listen: give the address of the receiver, or remove it."}
	errOTLPBadRetention = &InvalidDirectiveError{Directive: "otlp_trace_retention",
		message: "The otlp_trace_retention directive must be a positive duration, for example 10m."}
	errOTLPBadMax = &InvalidDirectiveError{Directive: "otlp_max_traces",
		message: "The otlp_max_traces directive must be a positive number, for example 1000."}
	errServeIncomplete = &InvalidDirectiveError{Directive: "awf_serve",
		message: "The awf_serve directive needs an address and a project, for example awf_serve http://127.0.0.1:8080 park."}
	errServeBadAddress = &InvalidDirectiveError{Directive: "awf_serve",
		message: "The awf_serve address must start with http:// or https:// and name a host, for example http://127.0.0.1:8080."}
	errServePlainWithTLS = &InvalidDirectiveError{Directive: "awf_serve",
		message: "The awf_serve address must start with https:// when serve_tls is set: the client certificate is never sent in clear text."}
	errBadServersFile = &InvalidDirectiveError{Directive: "servers_file",
		message: "The servers_file directive must be the path of a file, not of a folder, for example /var/lib/nexus-dashboard/servers.json."}
)

// errNoCertificate is the cause of a CA file that holds no PEM certificate.
var errNoCertificate = &InvalidDirectiveError{Directive: "ca", message: "The file holds no PEM certificate."}
