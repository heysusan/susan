package memory_test

import (
	"testing"

	"github.com/gplanchat/susan/internal/projects/infrastructure/contract"
	"github.com/gplanchat/susan/internal/projects/infrastructure/memory"
)

func TestMemoryPassesTheContract(t *testing.T) {
	contract.Run(t, func(*testing.T) contract.Repositories {
		s := memory.New()
		return contract.Repositories{Items: s.Items(), Requests: s.Requests(), States: s.States(), Confirmations: s.Confirmations(), Links: s.Links(), Favorites: s.Favorites()}
	})
}
