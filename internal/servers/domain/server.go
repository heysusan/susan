// Package domain holds the AWF servers the dashboard knows: a project name and the address of the awf serve that serves it.
package domain

import (
	"net/url"
	"strings"
	"time"
	"unicode"
)

const maxNameLength = 64

type ServerID string

// Name is the project a server serves: an awf serve only serves the project it was started in.
type Name string

// NewName trims the name and checks it is usable as a label.
func NewName(raw string) (Name, error) {
	name := strings.TrimSpace(raw)
	switch {
	case name == "":
		return "", &InvalidNameError{Problem: NameEmpty}
	case len([]rune(name)) > maxNameLength:
		return "", &InvalidNameError{Problem: NameTooLong}
	case strings.IndexFunc(name, unicode.IsControl) >= 0:
		return "", &InvalidNameError{Problem: NameHasControlCharacters}
	}
	return Name(name), nil
}

// Address is the base URL of an awf serve, normalized: lower-case scheme and host, no trailing slash.
type Address struct{ value string }

func (a Address) String() string { return a.value }

// NewAddress accepts an absolute http or https URL, without credentials, query or fragment.
func NewAddress(raw string) (Address, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return Address{}, &InvalidAddressError{Problem: AddressEmpty}
	}
	u, err := url.Parse(raw)
	if err != nil || u.Scheme == "" || u.Host == "" {
		return Address{}, &InvalidAddressError{Problem: AddressNotAbsolute}
	}
	switch {
	case u.Scheme != "http" && u.Scheme != "https":
		return Address{}, &InvalidAddressError{Problem: AddressScheme}
	case u.User != nil:
		return Address{}, &InvalidAddressError{Problem: AddressCredentials}
	case u.RawQuery != "" || u.Fragment != "" || strings.Contains(raw, "?") || strings.Contains(raw, "#"):
		return Address{}, &InvalidAddressError{Problem: AddressQueryOrFragment}
	case u.Hostname() == "":
		return Address{}, &InvalidAddressError{Problem: AddressNotAbsolute}
	}
	u.Scheme = strings.ToLower(u.Scheme)
	u.Host = strings.ToLower(u.Host)
	u.Path = strings.TrimRight(u.Path, "/")
	u.RawPath = ""
	return Address{value: u.String()}, nil
}

// Server is a registered awf serve.
type Server struct {
	id           ServerID
	name         Name
	address      Address
	registeredAt time.Time
}

func NewServer(id ServerID, name Name, address Address, registeredAt time.Time) Server {
	return Server{id: id, name: name, address: address, registeredAt: registeredAt}
}

func (s Server) ID() ServerID            { return s.id }
func (s Server) Name() Name              { return s.name }
func (s Server) Address() Address        { return s.address }
func (s Server) RegisteredAt() time.Time { return s.registeredAt }

// SameName tells whether two names are the same label, ignoring case.
func SameName(a, b Name) bool { return strings.EqualFold(string(a), string(b)) }
