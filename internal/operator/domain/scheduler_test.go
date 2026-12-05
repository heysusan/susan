package domain_test

import (
	"fmt"
	"reflect"
	"testing"

	"github.com/gplanchat/susan/internal/operator/domain"
)

// request crée un run en file, demandé à la seconde s.
func request(t *testing.T, id string, project string, s int) *domain.Run {
	t.Helper()
	run, err := domain.Request(domain.RunID(id), domain.ProjectID(project), "w", nil, at(s))
	if err != nil {
		t.Fatal(err)
	}
	return run
}

// active crée un run déjà admis.
func active(t *testing.T, id string, project string, s int) *domain.Run {
	t.Helper()
	run := request(t, id, project, s)
	if err := run.Admit(at(s)); err != nil {
		t.Fatal(err)
	}
	return run
}

func ids(list []domain.RunID) []string {
	out := []string{}
	for _, id := range list {
		out = append(out, string(id))
	}
	return out
}

func TestRunsStartInTheOrderOfTheirRequestWithinAProject(t *testing.T) {
	runs := []*domain.Run{request(t, "c", "p", 3), request(t, "a", "p", 1), request(t, "b", "p", 2)}

	got := ids(domain.Plan(runs, domain.Limits{Global: 10, DefaultPerProject: 2}))

	if !reflect.DeepEqual(got, []string{"a", "b"}) {
		t.Fatalf("attendu a puis b (plafond du projet : 2), reçu %v", got)
	}
}

func TestActiveRunsCountAgainstTheProjectCap(t *testing.T) {
	runs := []*domain.Run{active(t, "x", "p", 0), request(t, "a", "p", 1), request(t, "b", "p", 2)}

	got := ids(domain.Plan(runs, domain.Limits{Global: 10, DefaultPerProject: 2}))

	if !reflect.DeepEqual(got, []string{"a"}) {
		t.Fatalf("une place reste au projet, reçu %v", got)
	}
}

func TestAProjectAtItsCapDoesNotBlockTheOthers(t *testing.T) {
	runs := []*domain.Run{active(t, "x", "full", 0), request(t, "late", "full", 1), request(t, "a", "free", 2)}

	got := ids(domain.Plan(runs, domain.Limits{Global: 10, DefaultPerProject: 1}))

	if !reflect.DeepEqual(got, []string{"a"}) {
		t.Fatalf("le projet libre démarre, reçu %v", got)
	}
}

func TestTheGlobalCapBoundsAllProjectsTogether(t *testing.T) {
	runs := []*domain.Run{active(t, "x", "p", 0), active(t, "y", "q", 0), request(t, "a", "p", 1), request(t, "b", "q", 2)}

	got := ids(domain.Plan(runs, domain.Limits{Global: 3, DefaultPerProject: 5}))

	if len(got) != 1 {
		t.Fatalf("une seule place globale reste, reçu %v", got)
	}
}

func TestAFreedSlotGoesToTheProjectWithTheFewestRunningRuns(t *testing.T) {
	runs := []*domain.Run{
		active(t, "a1", "busy", 0), active(t, "a2", "busy", 0),
		active(t, "b1", "calm", 0),
		request(t, "wb", "busy", 1), request(t, "wc", "calm", 5), // busy a demandé en premier, mais a deux runs en cours
	}

	got := ids(domain.Plan(runs, domain.Limits{Global: 4, DefaultPerProject: 9}))

	if !reflect.DeepEqual(got, []string{"wc"}) {
		t.Fatalf("la place va au projet qui a le moins de runs en cours, reçu %v", got)
	}
}

func TestAProjectThatQueuesALotDoesNotStarveAnother(t *testing.T) {
	var runs []*domain.Run
	for i := 0; i < 6; i++ {
		runs = append(runs, request(t, fmt.Sprintf("a%d", i), "greedy", i))
	}
	runs = append(runs, request(t, "b0", "modest", 10))

	got := ids(domain.Plan(runs, domain.Limits{Global: 3, DefaultPerProject: 9}))

	if !reflect.DeepEqual(got, []string{"a0", "b0", "a1"}) {
		t.Fatalf("les places alternent entre les projets, reçu %v", got)
	}
}

func TestPerProjectLimitsOverrideTheDefault(t *testing.T) {
	runs := []*domain.Run{request(t, "a", "small", 1), request(t, "b", "small", 2), request(t, "c", "big", 3), request(t, "d", "big", 4)}

	got := ids(domain.Plan(runs, domain.Limits{Global: 10, DefaultPerProject: 2, PerProject: map[domain.ProjectID]int{"small": 1}}))

	if !reflect.DeepEqual(got, []string{"a", "c", "d"}) {
		t.Fatalf("small est limité à 1, big garde 2, reçu %v", got)
	}
}

func TestTerminalRunsHoldNoSlot(t *testing.T) {
	done := active(t, "x", "p", 0)
	_ = done.MarkLost(at(5))
	runs := []*domain.Run{done, request(t, "a", "p", 1)}

	got := ids(domain.Plan(runs, domain.Limits{Global: 1, DefaultPerProject: 1}))

	if !reflect.DeepEqual(got, []string{"a"}) {
		t.Fatalf("un run perdu libère sa place, reçu %v", got)
	}
}

func TestNothingStartsWhenNoSlotIsFree(t *testing.T) {
	runs := []*domain.Run{active(t, "x", "p", 0), request(t, "a", "p", 1)}

	if got := domain.Plan(runs, domain.Limits{Global: 1, DefaultPerProject: 5}); len(got) != 0 {
		t.Fatalf("aucune place, reçu %v", got)
	}
	if got := domain.Plan(runs, domain.Limits{Global: 0, DefaultPerProject: 5}); len(got) != 0 {
		t.Fatalf("un plafond nul n'admet rien, reçu %v", got)
	}
}

func TestPlanIsDeterministicAndDoesNotChangeTheRuns(t *testing.T) {
	runs := []*domain.Run{request(t, "b", "p", 1), request(t, "a", "q", 1), request(t, "c", "r", 1)} // mêmes dates de demande
	limits := domain.Limits{Global: 2, DefaultPerProject: 5}

	first, second := ids(domain.Plan(runs, limits)), ids(domain.Plan(runs, limits))

	if !reflect.DeepEqual(first, second) || !reflect.DeepEqual(first, []string{"a", "b"}) {
		t.Fatalf("à dates égales, l'identifiant départage : %v puis %v", first, second)
	}
	for _, run := range runs {
		if run.State() != domain.Queued {
			t.Fatalf("Plan ne change pas l'état des runs, %s est %s", run.ID(), run.State())
		}
	}
}

func TestQueuePositionsAreCountedPerProject(t *testing.T) {
	runs := []*domain.Run{request(t, "b", "p", 2), request(t, "a", "p", 1), request(t, "z", "q", 1), active(t, "r", "p", 0)}

	got := domain.QueuePositions(runs)

	if got["a"] != 1 || got["b"] != 2 || got["z"] != 1 {
		t.Fatalf("positions : %v", got)
	}
	if _, queued := got["r"]; queued {
		t.Fatal("un run actif n'a pas de position dans la file")
	}
}
