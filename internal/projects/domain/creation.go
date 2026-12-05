package domain

// AuthorizeCreation checks that by may create an item of this type. A person creates any type. An agent creates a Bug or a
// Spike only, and only while the agents created fewer than cap items in the sprint. The caller counts agentCreated and
// reads the limit from the settings of the project; a limit of zero forbids agent creation.
func AuthorizeCreation(typ ItemType, by Creator, agentCreated, limit int) error {
	if by.Kind != Agent {
		return nil
	}
	switch {
	case typ != Bug && typ != Spike:
		return &AgentTypeForbiddenError{Type: typ}
	case agentCreated >= limit:
		return &AgentCapReachedError{Cap: limit}
	}
	return nil
}
