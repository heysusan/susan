package domain

// Messages are stable; what was wrong is in the typed Problem.

type NameProblem string

const (
	NameEmpty                NameProblem = "empty"
	NameTooLong              NameProblem = "too_long"
	NameHasControlCharacters NameProblem = "control_characters"
)

type InvalidNameError struct{ Problem NameProblem }

func (*InvalidNameError) Error() string { return "The server name is not valid." }

type AddressProblem string

const (
	AddressEmpty           AddressProblem = "empty"
	AddressNotAbsolute     AddressProblem = "not_absolute"
	AddressScheme          AddressProblem = "scheme"
	AddressCredentials     AddressProblem = "credentials"
	AddressQueryOrFragment AddressProblem = "query_or_fragment"
)

type InvalidAddressError struct{ Problem AddressProblem }

func (*InvalidAddressError) Error() string { return "The server address is not valid." }
