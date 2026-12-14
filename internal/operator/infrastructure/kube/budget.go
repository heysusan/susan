package kube

import (
	"context"
	"encoding/json"
	"log/slog"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/util/retry"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"

	"github.com/gplanchat/susan/internal/operator/domain"
)

// BudgetLabel marks the ConfigMap that holds the budget of a project.
const BudgetLabel = "nexus.dashboard/budget"

const (
	budgetName = "nexus-budget"
	budgetKey  = "budget.json"
)

// BudgetConfigMaps keeps the budget of each project in the ConfigMap nexus-budget of its namespace.
type BudgetConfigMaps struct {
	r   client.Reader
	c   client.Client
	log *slog.Logger
}

func NewBudgetConfigMaps(r client.Reader, c client.Client, log *slog.Logger) *BudgetConfigMaps {
	return &BudgetConfigMaps{r: r, c: c, log: log}
}

// budgetRow is the stored form of a budget, the same as on SQLite. It does not follow the Go type, so a rename in the
// domain keeps the ConfigMaps readable. Euro amounts are integer micros.
type budgetRow struct {
	Project     string      `json:"project"`
	Tokens      *uint64     `json:"tokens,omitempty"`
	EurosMicros *int64      `json:"euros_micros,omitempty"`
	History     []changeRow `json:"history"`
}

type changeRow struct {
	At     time.Time `json:"at"`
	Author string    `json:"author"`
	Kind   string    `json:"kind"`
	Old    *uint64   `json:"old,omitempty"`
	New    *uint64   `json:"new,omitempty"`
}

func toBudgetRow(b *domain.Budget) budgetRow {
	s := b.Snapshot()
	row := budgetRow{Project: string(s.Project), Tokens: s.Caps.Tokens, History: []changeRow{}}
	if s.Caps.Euros != nil {
		euros := int64(*s.Caps.Euros)
		row.EurosMicros = &euros
	}
	for _, c := range s.History {
		row.History = append(row.History, changeRow{At: c.At, Author: c.Author, Kind: string(c.Kind), Old: c.Old, New: c.New})
	}
	return row
}

func fromBudgetRow(project, raw string) (*domain.Budget, error) {
	var row budgetRow
	if err := json.Unmarshal([]byte(raw), &row); err != nil {
		return nil, &CorruptBudgetError{Project: project, Err: err}
	}
	s := domain.BudgetSnapshot{Project: domain.ProjectID(row.Project), Caps: domain.Caps{Tokens: row.Tokens}}
	if row.EurosMicros != nil {
		euros := domain.Micros(*row.EurosMicros)
		s.Caps.Euros = &euros
	}
	for _, c := range row.History {
		s.History = append(s.History, domain.Change{At: c.At, Author: c.Author, Kind: domain.CapKind(c.Kind), Old: c.Old, New: c.New})
	}
	b, err := domain.RestoreBudget(s)
	if err != nil {
		return nil, &CorruptBudgetError{Project: project, Err: err}
	}
	return b, nil
}

// Get reads the budget of a project; a project without the ConfigMap has an empty one.
func (b *BudgetConfigMaps) Get(ctx context.Context, project domain.ProjectID) (*domain.Budget, error) {
	var cm corev1.ConfigMap
	err := b.r.Get(ctx, client.ObjectKey{Namespace: string(project), Name: budgetName}, &cm)
	if apierrors.IsNotFound(err) {
		return domain.NewBudget(project), nil
	}
	if err != nil {
		return nil, &BudgetError{Op: "get", Err: err}
	}
	return fromBudgetRow(string(project), cm.Data[budgetKey])
}

func (b *BudgetConfigMaps) Save(ctx context.Context, budget *domain.Budget) error {
	data, err := json.Marshal(toBudgetRow(budget))
	if err != nil {
		return &BudgetError{Op: "save", Err: err}
	}
	err = retry.RetryOnConflict(retry.DefaultRetry, func() error {
		cm := &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Namespace: string(budget.Project()), Name: budgetName}}
		_, err := controllerutil.CreateOrUpdate(ctx, b.c, cm, func() error {
			cm.Labels = map[string]string{BudgetLabel: "true"}
			cm.Data = map[string]string{budgetKey: string(data)}
			return nil
		})
		return err
	})
	if err != nil {
		return &BudgetError{Op: "save", Err: err}
	}
	return nil
}

// All lists the budgets of every namespace by label.
func (b *BudgetConfigMaps) All(ctx context.Context) ([]*domain.Budget, error) {
	var maps corev1.ConfigMapList
	if err := b.r.List(ctx, &maps, client.MatchingLabels{BudgetLabel: "true"}); err != nil {
		return nil, &BudgetError{Op: "all", Err: err}
	}
	var out []*domain.Budget
	for _, cm := range maps.Items {
		budget, err := fromBudgetRow(cm.Namespace, cm.Data[budgetKey])
		if err != nil {
			return nil, err
		}
		out = append(out, budget)
	}
	return out, nil
}
