package domain

import (
	"net"
	"net/url"
	"strings"
)

// Endpoint is the address of the operator: https anywhere, http on the loopback only.
type Endpoint struct{ base string }

func NewEndpoint(raw string) (Endpoint, error) {
	u, err := url.Parse(raw)
	if err != nil || u.Hostname() == "" || (u.Scheme != "http" && u.Scheme != "https") {
		return Endpoint{}, &InvalidEndpointError{}
	}
	if u.Scheme == "http" && !loopback(u.Hostname()) {
		return Endpoint{}, &InsecureEndpointError{Host: u.Hostname()}
	}
	// The token comes from SUSAN_TOKEN or susan/config.json, never from the address; a query or a fragment would land in the middle of every joined path.
	if u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || strings.Contains(raw, "#") {
		return Endpoint{}, &InvalidEndpointError{}
	}
	return Endpoint{base: strings.TrimRight(u.String(), "/")}, nil
}

// URL appends an absolute path to the address.
func (e Endpoint) URL(path string) string { return e.base + path }

func loopback(host string) bool {
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}
