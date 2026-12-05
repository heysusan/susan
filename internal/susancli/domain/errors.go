package domain

// Messages are stable; the context lives in typed fields. No error carries a credential.

// InvalidEndpointError reports an operator address that is no http or https URL with a host.
type InvalidEndpointError struct{}

func (*InvalidEndpointError) Error() string {
	return "The operator address must be an https:// URL with a host name."
}

// InsecureEndpointError reports a clear-text http address outside the loopback. Host never holds credentials.
type InsecureEndpointError struct{ Host string }

func (*InsecureEndpointError) Error() string {
	return "The operator address uses http:// outside the loopback: use https://."
}

// UnknownStateError reports a run state the client does not know: the operator is newer than susan.
type UnknownStateError struct{ State string }

func (*UnknownStateError) Error() string {
	return "The operator reports a run state that susan does not know."
}
