package memory_test

import (
	"testing"

	"github.com/gplanchat/susan/internal/projects/application"
	"github.com/gplanchat/susan/internal/projects/infrastructure/forgecontract"
	"github.com/gplanchat/susan/internal/projects/infrastructure/memory"
)

func memoryFixture(*testing.T) forgecontract.Fixture {
	f, store := memory.NewForge(), memory.New()
	return forgecontract.Fixture{
		Forge: f, Seed: f.Seed, Delivery: f.Delivery, Items: store.Items(), Requests: store.Requests(),
		Tamper: func(w application.Webhook) application.Webhook { w.Signature = "forged"; return w },
	}
}

func TestTheInMemoryForgePassesTheForgeContract(t *testing.T) {
	forgecontract.Run(t, memoryFixture)
}

func TestTheStatusOfAnItemFollowsTheInMemoryForge(t *testing.T) {
	forgecontract.RunStatuses(t, memoryFixture)
}
