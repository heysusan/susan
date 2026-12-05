package application

import "github.com/gplanchat/susan/internal/servers/domain"

// EnsureAvailable is the rule every Registry applies when adding a server: a name (ignoring case) and an address
// belong to one server only. It returns *NameTakenError or *AddressTakenError.
func EnsureAvailable(existing []domain.Server, candidate domain.Server) error {
	for _, s := range existing {
		if domain.SameName(s.Name(), candidate.Name()) {
			return &NameTakenError{Name: candidate.Name()}
		}
		if s.Address() == candidate.Address() {
			return &AddressTakenError{Address: candidate.Address()}
		}
	}
	return nil
}

// Without returns the servers minus the one with this identifier, or *ServerNotFoundError.
func Without(existing []domain.Server, id domain.ServerID) ([]domain.Server, error) {
	for i, s := range existing {
		if s.ID() == id {
			out := make([]domain.Server, 0, len(existing)-1)
			out = append(out, existing[:i]...)
			return append(out, existing[i+1:]...), nil
		}
	}
	return nil, &ServerNotFoundError{ID: id}
}
