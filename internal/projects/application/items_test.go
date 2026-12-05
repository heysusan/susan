package application_test

import (
	"context"
	"errors"
	"strconv"
	"testing"

	"github.com/gplanchat/susan/internal/projects/application"
	"github.com/gplanchat/susan/internal/projects/domain"
)

type seqIDs struct{ n int }

func (s *seqIDs) New() string { s.n++; return "item-" + strconv.Itoa(s.n) }

type fakeValidator struct {
	valid        map[string]bool
	err          error
	calls        []string
	repositories []string // the repository of each call, in call order
}

func (v *fakeValidator) Valid(_ context.Context, repository, change string) (bool, error) {
	v.calls = append(v.calls, change)
	v.repositories = append(v.repositories, repository)
	return v.valid[change], v.err
}

type fakeRunItems map[domain.RunID]domain.ItemID

func (f fakeRunItems) ItemOf(_ context.Context, run domain.RunID) (domain.ItemID, bool, error) {
	id, ok := f[run]
	return id, ok, nil
}

type itemRig struct {
	*env
	validator *fakeValidator
}

func newItemRig(t *testing.T) *itemRig {
	t.Helper()
	e := newEnv(t)
	v := &fakeValidator{valid: map[string]bool{"add-auth": true}}
	e.svc.IDs, e.svc.Validator = &seqIDs{}, v
	e.svc.Confirmations = e.store.Confirmations()
	e.svc.Facts = application.CombineFacts{e.facts, application.ConfirmationFacts{Confirmations: e.store.Confirmations()}}
	e.svc.Settings.AgentTickets = 2
	return &itemRig{env: e, validator: v}
}

var (
	you   = domain.Creator{Kind: domain.Human, Name: "gregory"}
	agent = domain.Creator{Kind: domain.Agent, Name: "run-1"}
)

func task(title string) application.NewItem {
	return application.NewItem{Type: domain.Task, Title: title, Priority: domain.P1, Change: "add-auth"}
}

func TestAPersonCreatesAnyTypeOfItemInTheBacklog(t *testing.T) {
	r := newItemRig(t)

	for _, typ := range []domain.ItemType{domain.Epic, domain.Task, domain.Bug, domain.Spike} {
		n := task("x")
		n.Type = typ
		v, err := r.svc.CreateItem(context.Background(), n, you)

		if err != nil || v.Status != domain.Backlog || v.Item.Creator() != you {
			t.Errorf("%s : statut %s, créateur %+v, erreur %v", typ, v.Status, v.Item.Creator(), err)
		}
	}
}

func TestAnAgentCreatesOnlyBugsAndSpikesWithinTheCap(t *testing.T) {
	r := newItemRig(t)
	ctx := context.Background()

	_, err := r.svc.CreateItem(ctx, task("t"), agent)
	var forbidden *domain.AgentTypeForbiddenError
	if !errors.As(err, &forbidden) {
		t.Fatalf("Task par un agent : %v", err)
	}
	bug := application.NewItem{Type: domain.Bug, Title: "b", Priority: domain.P0}
	for i := 0; i < 2; i++ {
		if _, err := r.svc.CreateItem(ctx, bug, agent); err != nil {
			t.Fatalf("Bug %d : %v", i, err)
		}
	}
	_, err = r.svc.CreateItem(ctx, bug, agent)
	var capped *domain.AgentCapReachedError
	if !errors.As(err, &capped) || capped.Cap != 2 {
		t.Fatalf("troisième Bug : %v", err)
	}
	if _, err := r.svc.CreateItem(ctx, task("par une personne"), you); err != nil {
		t.Errorf("une personne n'est pas limitée par le plafond : %v", err)
	}
}

func TestAnItemNamingAMissingParentOrBlockerIsRefused(t *testing.T) {
	r := newItemRig(t)
	n := task("t")
	n.Parent = "nope"

	_, err := r.svc.CreateItem(context.Background(), n, you)

	var missing *application.ItemNotFoundError
	if !errors.As(err, &missing) || missing.ItemID != "nope" {
		t.Fatalf("erreur : %v", err)
	}
	n = task("t")
	n.BlockedBy = []domain.ItemID{"ghost"}
	if _, err := r.svc.CreateItem(context.Background(), n, you); !errors.As(err, &missing) || missing.ItemID != "ghost" {
		t.Fatalf("bloqueur : %v", err)
	}
}

func TestItemsAreListedByPriorityAndFiltered(t *testing.T) {
	r := newItemRig(t)
	ctx := context.Background()
	epic, _ := r.svc.CreateItem(ctx, application.NewItem{Type: domain.Epic, Title: "e", Priority: domain.P2}, you)
	low := task("bas")
	low.Priority, low.Parent = domain.P3, epic.Item.ID()
	urgent := application.NewItem{Type: domain.Bug, Title: "urgent", Priority: domain.P0}
	_, _ = r.svc.CreateItem(ctx, low, you)
	_, _ = r.svc.CreateItem(ctx, urgent, you)

	all, _ := r.svc.ListItems(ctx, application.ItemFilter{})
	bugs, _ := r.svc.ListItems(ctx, application.ItemFilter{Type: domain.Bug})
	children, _ := r.svc.ListItems(ctx, application.ItemFilter{Parent: epic.Item.ID()})
	ready, _ := r.svc.ListItems(ctx, application.ItemFilter{Status: domain.Ready})

	if len(all) != 4 || all[0].Item.Title() != "urgent" || all[3].Item.Title() != "bas" {
		t.Errorf("tous : %v", all)
	}
	if len(bugs) != 1 || len(children) != 1 || len(ready) != 0 {
		t.Errorf("bugs %d, enfants %d, prêts %d", len(bugs), len(children), len(ready))
	}
}

func TestYouConfirmAnItemWhoseChangeIsValidAndItBecomesReady(t *testing.T) {
	r := newItemRig(t)
	ctx := context.Background()
	created, _ := r.svc.CreateItem(ctx, task("t"), you)

	v, err := r.svc.ConfirmItem(ctx, created.Item.ID(), you)

	if err != nil || v.Status != domain.Ready {
		t.Fatalf("statut %s, erreur %v", v.Status, err)
	}
	if len(r.validator.calls) != 1 || r.validator.calls[0] != "add-auth" {
		t.Errorf("validations : %v", r.validator.calls)
	}
	_, again := r.svc.ConfirmItem(ctx, created.Item.ID(), you)
	var notBacklog *domain.NotInBacklogError
	if !errors.As(again, &notBacklog) || notBacklog.Status != domain.Ready {
		t.Errorf("seconde confirmation : %v", again)
	}
}

func TestAnInvalidChangeAnAgentOrAMissingChangeCannotBeConfirmed(t *testing.T) {
	r := newItemRig(t)
	ctx := context.Background()
	bad := task("t")
	bad.Change = "broken"
	invalidItem, _ := r.svc.CreateItem(ctx, bad, you)
	noChange := task("t")
	noChange.Change = ""
	bare, _ := r.svc.CreateItem(ctx, noChange, you)
	ok, _ := r.svc.CreateItem(ctx, task("ok"), you)

	_, errInvalid := r.svc.ConfirmItem(ctx, invalidItem.Item.ID(), you)
	_, errBare := r.svc.ConfirmItem(ctx, bare.Item.ID(), you)
	_, errAgent := r.svc.ConfirmItem(ctx, ok.Item.ID(), agent)

	var invalid *domain.InvalidChangeError
	var missing *domain.MissingChangeError
	var human *domain.HumanOnlyError
	if !errors.As(errInvalid, &invalid) || !errors.As(errBare, &missing) || !errors.As(errAgent, &human) {
		t.Fatalf("invalide %v, sans change %v, agent %v", errInvalid, errBare, errAgent)
	}
	if got, _ := r.svc.Status(ctx, invalidItem.Item.ID()); got.Status != domain.Backlog {
		t.Errorf("l'item reste en backlog : %s", got.Status)
	}
	if len(r.validator.calls) != 1 {
		t.Errorf("la validation ne tourne que pour une personne, en backlog, avec un change : %v", r.validator.calls)
	}
}

func TestAValidationThatCannotRunIsAStorageStyleErrorNotAnInvalidChange(t *testing.T) {
	r := newItemRig(t)
	cause := errors.New("openspec introuvable")
	r.validator.err = cause
	created, _ := r.svc.CreateItem(context.Background(), task("t"), you)

	_, err := r.svc.ConfirmItem(context.Background(), created.Item.ID(), you)

	var storage *application.StorageError
	if !errors.As(err, &storage) || !errors.Is(err, cause) {
		t.Fatalf("erreur : %v", err)
	}
}

func TestARequestWithoutItemTakesTheItemOfItsRun(t *testing.T) {
	r := newItemRig(t)
	r.svc.RunItems = fakeRunItems{"run-1": "a"}
	c := deposit("")

	q, created, err := r.svc.Deposit(context.Background(), c)

	if err != nil || !created || q.Item() != "a" {
		t.Fatalf("demande %+v, créée %v, erreur %v", q, created, err)
	}
	c.Run, c.QuestionID = "run-2", "q9"
	_, _, err = r.svc.Deposit(context.Background(), c)
	var none *application.RunHasNoItemError
	if !errors.As(err, &none) || none.Run != "run-2" {
		t.Fatalf("run sans item : %v", err)
	}
}

func TestRequestsAreListedOpenFirstByDeadlineAndFilteredByItem(t *testing.T) {
	r := newItemRig(t)
	ctx := context.Background()
	r.addItem(t, "b", domain.Task)
	late := deposit("a")
	late.Kind = domain.Validation
	late.QuestionID = "late"
	soon := deposit("b")
	soon.QuestionID = "soon"
	soon.Run = "run-2"
	_, _, _ = r.svc.Deposit(ctx, late)
	q, _, _ := r.svc.Deposit(ctx, soon)
	_ = r.svc.Answer(ctx, q.ID(), "sqlite")

	open, _ := r.svc.ListRequests(ctx, domain.RequestOpen, "")
	answered, _ := r.svc.ListRequests(ctx, domain.RequestAnswered, "")
	all, _ := r.svc.ListRequests(ctx, "", "")
	ofA, _ := r.svc.ListRequests(ctx, "", "a")

	if len(open) != 1 || open[0].Kind() != domain.Validation || len(answered) != 1 || len(all) != 2 || len(ofA) != 1 {
		t.Fatalf("ouvertes %d, répondues %d, toutes %d, de a %d", len(open), len(answered), len(all), len(ofA))
	}
	if _, err := r.svc.GetRequest(ctx, "nope"); err == nil {
		t.Error("une demande inconnue est trouvée")
	}
}
