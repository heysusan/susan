package domain_test

import (
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/gplanchat/susan/internal/projects/domain"
)

func spec() domain.ItemSpec {
	return domain.ItemSpec{
		ID: "item-1", Type: domain.Task, Title: "Ajouter le port Forge", Description: "Lecture des PR et de la CI",
		Priority: domain.P2, Parent: "epic-1", Change: "agent-requests", BlockedBy: []domain.ItemID{"item-0"},
		Creator: domain.Creator{Kind: domain.Human, Name: "gplanchat"}, ExternalRef: "JIRA-42",
	}
}

func TestATaskKeepsTheNameOfItsChangeAndEveryField(t *testing.T) {
	item, err := domain.NewItem(spec())
	if err != nil {
		t.Fatal(err)
	}

	if item.ID() != "item-1" || item.Type() != domain.Task || item.Title() != "Ajouter le port Forge" ||
		item.Description() != "Lecture des PR et de la CI" || item.Priority() != domain.P2 ||
		item.Parent() != "epic-1" || item.Change() != "agent-requests" || item.ExternalRef() != "JIRA-42" {
		t.Fatalf("champs : %+v", item)
	}
	if want := (domain.Creator{Kind: domain.Human, Name: "gplanchat"}); item.Creator() != want {
		t.Fatalf("créateur : %+v", item.Creator())
	}
	if got := item.BlockedBy(); !reflect.DeepEqual(got, []domain.ItemID{"item-0"}) {
		t.Fatalf("liens : %v", got)
	}
}

func TestEveryKnownTypeIsAccepted(t *testing.T) {
	for _, typ := range []domain.ItemType{domain.Epic, domain.Task, domain.SubTask, domain.Bug, domain.Spike} {
		s := spec()
		s.Type = typ
		if _, err := domain.NewItem(s); err != nil {
			t.Fatalf("%s : %v", typ, err)
		}
	}
}

func TestAnUnknownTypeIsRefusedWithAReadableCause(t *testing.T) {
	s := spec()
	s.Type = "Story"

	_, err := domain.NewItem(s)

	var unknown *domain.UnknownItemTypeError
	if !errors.As(err, &unknown) || unknown.Value != "Story" {
		t.Fatalf("erreur : %v", err)
	}
	if strings.Contains(err.Error(), "Story") || !strings.Contains(err.Error(), "Epic, Task, Sub-task, Bug or Spike") {
		t.Fatalf("le message est constant et dit quoi faire : %q", err.Error())
	}
}

func TestAnItemNeedsAnIdAndATitle(t *testing.T) {
	for field, mutate := range map[string]func(*domain.ItemSpec){
		"id":    func(s *domain.ItemSpec) { s.ID = "" },
		"title": func(s *domain.ItemSpec) { s.Title = "  " },
	} {
		s := spec()
		mutate(&s)

		_, err := domain.NewItem(s)

		var invalid *domain.InvalidItemError
		if !errors.As(err, &invalid) || invalid.Field != field {
			t.Fatalf("%s : %v", field, err)
		}
	}
}

func TestAPriorityOutsideP0ToP3IsRefused(t *testing.T) {
	s := spec()
	s.Priority = "P9"

	_, err := domain.NewItem(s)

	var unknown *domain.UnknownPriorityError
	if !errors.As(err, &unknown) || unknown.Value != "P9" {
		t.Fatalf("erreur : %v", err)
	}
}

func TestACreatorIsAHumanOrAnAgentWithAName(t *testing.T) {
	for _, c := range []domain.Creator{{Kind: "robot", Name: "x"}, {Kind: domain.Agent, Name: ""}} {
		s := spec()
		s.Creator = c

		_, err := domain.NewItem(s)

		var invalid *domain.InvalidItemError
		if !errors.As(err, &invalid) || invalid.Field != "creator" {
			t.Fatalf("%+v : %v", c, err)
		}
	}
}

func TestAnItemIsNeitherItsOwnParentNorItsOwnBlocker(t *testing.T) {
	for field, mutate := range map[string]func(*domain.ItemSpec){
		"parent":     func(s *domain.ItemSpec) { s.Parent = s.ID },
		"blocked_by": func(s *domain.ItemSpec) { s.BlockedBy = []domain.ItemID{"item-0", s.ID} },
	} {
		s := spec()
		mutate(&s)

		_, err := domain.NewItem(s)

		var self *domain.SelfLinkError
		if !errors.As(err, &self) || self.Field != field || self.ItemID != "item-1" {
			t.Fatalf("%s : %v", field, err)
		}
	}
}

func TestBlockingLinksAreKeptOnceInTheOrderGiven(t *testing.T) {
	s := spec()
	s.BlockedBy = []domain.ItemID{"b", "a", "b"}

	item, err := domain.NewItem(s)
	if err != nil {
		t.Fatal(err)
	}

	if got := item.BlockedBy(); !reflect.DeepEqual(got, []domain.ItemID{"b", "a"}) {
		t.Fatalf("liens : %v", got)
	}
}

func TestChangingWhatTheCallerGaveOrWhatTheItemReturnsLeavesTheItemAlone(t *testing.T) {
	s := spec()
	item, _ := domain.NewItem(s)

	s.BlockedBy[0] = "altered"
	item.BlockedBy()[0] = "altered"

	if got := item.BlockedBy(); !reflect.DeepEqual(got, []domain.ItemID{"item-0"}) {
		t.Fatalf("liens : %v", got)
	}
}

func TestAnItemWithoutOptionalFieldsIsValid(t *testing.T) {
	item, err := domain.NewItem(domain.ItemSpec{
		ID: "b-1", Type: domain.Bug, Title: "Run perdu", Priority: domain.P1,
		Creator: domain.Creator{Kind: domain.Agent, Name: "run-7"},
	})
	if err != nil {
		t.Fatal(err)
	}

	if item.Parent() != "" || item.Change() != "" || item.ExternalRef() != "" || len(item.BlockedBy()) != 0 {
		t.Fatalf("champs facultatifs : %+v", item)
	}
}

func TestItemProject(t *testing.T) {
	t.Run("an item created with a project returns it with its spaces trimmed", func(t *testing.T) {
		s := spec()
		s.Project = " susan "

		item, err := domain.NewItem(s)
		if err != nil {
			t.Fatal(err)
		}

		if got := item.Project(); got != "susan" {
			t.Fatalf("projet : %q", got)
		}
	})

	t.Run("an item created without a project returns none", func(t *testing.T) {
		item, err := domain.NewItem(spec())
		if err != nil {
			t.Fatal(err)
		}

		if got := item.Project(); got != "" {
			t.Fatalf("projet : %q", got)
		}
	})
}

func TestAnItemCreatedWithAProjectKeepsIt(t *testing.T) {
	s := spec()
	s.Project = "p1"

	item, err := domain.NewItem(s)
	if err != nil {
		t.Fatal(err)
	}

	if item.Project() != "p1" {
		t.Fatalf("projet : %q", item.Project())
	}
}

func TestAnItemWithoutAProjectIsValidAndHasAnEmptyProject(t *testing.T) {
	item, err := domain.NewItem(spec())
	if err != nil {
		t.Fatal(err)
	}

	if item.Project() != "" {
		t.Fatalf("projet : %q", item.Project())
	}
}

func TestAnItemWithoutAProjectAdoptsTheOneGiven(t *testing.T) {
	item, _ := domain.NewItem(spec())

	if !item.AdoptProject("p1") {
		t.Fatal("AdoptProject(p1) rend faux sur un item sans projet")
	}
	if item.Project() != "p1" {
		t.Fatalf("projet : %q", item.Project())
	}
}

func TestAnItemWithAProjectKeepsItWhenAnotherIsOffered(t *testing.T) {
	s := spec()
	s.Project = "p1"
	item, _ := domain.NewItem(s)

	if item.AdoptProject("p2") {
		t.Fatal("AdoptProject(p2) rend vrai sur un item de projet p1")
	}
	if item.Project() != "p1" {
		t.Fatalf("projet : %q", item.Project())
	}
}

func TestAnEmptyProjectIsNotAdopted(t *testing.T) {
	item, _ := domain.NewItem(spec())

	if item.AdoptProject("") {
		t.Fatal("AdoptProject(\"\") rend vrai")
	}
	if item.Project() != "" {
		t.Fatalf("projet : %q", item.Project())
	}
}

func TestAnItemWithoutAChangeAdoptsTheOneGiven(t *testing.T) {
	s := spec()
	s.Change = ""
	item, _ := domain.NewItem(s)

	if !item.AdoptChange("c") {
		t.Fatal("AdoptChange(c) rend faux sur un item sans change")
	}
	if item.Change() != "c" {
		t.Fatalf("change : %q", item.Change())
	}
}

func TestAnItemWithAChangeKeepsItWhenAnotherIsOffered(t *testing.T) {
	s := spec()
	s.Change = "c"
	item, _ := domain.NewItem(s)

	if item.AdoptChange("d") {
		t.Fatal("AdoptChange(d) rend vrai sur un item de change c")
	}
	if item.Change() != "c" {
		t.Fatalf("change : %q", item.Change())
	}
}

func TestAnEmptyChangeIsNotAdopted(t *testing.T) {
	s := spec()
	s.Change = ""
	item, _ := domain.NewItem(s)

	if item.AdoptChange("") {
		t.Fatal("AdoptChange(\"\") rend vrai")
	}
	if item.Change() != "" {
		t.Fatalf("change : %q", item.Change())
	}
}

func TestAnItemWithoutProjectGetsOneOnceAndATrimmedOne(t *testing.T) {
	s := spec()
	s.Project = ""
	item, _ := domain.NewItem(s)

	var invalid *domain.InvalidItemError
	if err := item.AssignProject("  "); !errors.As(err, &invalid) || invalid.Field != "project" {
		t.Fatalf("projet vide : %v", err)
	}
	if err := item.AssignProject(" susan "); err != nil || item.Project() != "susan" {
		t.Fatalf("attribution : %v, projet %q", err, item.Project())
	}
	var already *domain.ProjectAlreadySetError
	if err := item.AssignProject("other"); !errors.As(err, &already) || already.Project != "susan" || item.Project() != "susan" {
		t.Fatalf("seconde attribution : %v, projet %q", err, item.Project())
	}
}

func TestAnItemIsClosedOnceWithItsReason(t *testing.T) {
	item, _ := domain.NewItem(spec())
	at := time.Date(2026, 11, 25, 10, 0, 0, 0, time.UTC)
	if item.Closed() {
		t.Fatal("un item neuf est ouvert")
	}

	if err := item.Close(at, " test item "); err != nil || !item.ClosedAt().Equal(at) || item.CloseReason() != "test item" || !item.Closed() {
		t.Fatalf("fermeture : %v, %v %q", err, item.ClosedAt(), item.CloseReason())
	}
	var closed *domain.ItemClosedError
	if err := item.Close(at.Add(time.Hour), "again"); !errors.As(err, &closed) || !item.ClosedAt().Equal(at) {
		t.Fatalf("seconde fermeture : %v, %v", err, item.ClosedAt())
	}
}

func TestAClosedItemKeepsItsClosureThroughItsSpec(t *testing.T) {
	s := spec()
	s.ClosedAt, s.CloseReason = time.Date(2026, 11, 25, 10, 0, 0, 0, time.UTC), "doublon"
	item, err := domain.NewItem(s)
	if err != nil || !item.ClosedAt().Equal(s.ClosedAt) || item.CloseReason() != "doublon" {
		t.Fatalf("%v %v %q", err, item.ClosedAt(), item.CloseReason())
	}
}
