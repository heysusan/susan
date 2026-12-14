package kube

import (
	"context"
	"encoding/json"
	"fmt"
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

// UsageLabel marks the ConfigMaps that hold the token consumption of a run.
const UsageLabel = "nexus.dashboard/usage"

// UsageConfigMaps keeps the token consumption in the cluster, so that it survives a restart of the operator: one
// ConfigMap per run, in the namespace of its project, with one key per step (the event number, padded so that the keys
// sort). A key is set again by a resend and never counts twice.
type UsageConfigMaps struct {
	r   client.Reader
	c   client.Client
	log *slog.Logger
}

func NewUsageConfigMaps(r client.Reader, c client.Client, log *slog.Logger) *UsageConfigMaps {
	return &UsageConfigMaps{r: r, c: c, log: log}
}

// row is the stored form of a Consumption: it does not follow the Go type if that one changes.
type row struct {
	Run            string    `json:"run"`
	Project        string    `json:"project"`
	Emitter        string    `json:"emitter,omitempty"` // empty for the agent, whose rows predate the other emitters
	Seq            uint64    `json:"seq"`
	Step           string    `json:"step"`
	Provider       string    `json:"provider"`
	Model          string    `json:"model"`
	Total          uint64    `json:"total"`
	Input          uint64    `json:"input"`
	Output         uint64    `json:"output"`
	Cache          uint64    `json:"cache"`
	BreakdownKnown bool      `json:"breakdownKnown"`
	At             time.Time `json:"at"`
}

func rowEmitter(e domain.Emitter) string {
	if e == domain.EmitterAgent {
		return ""
	}
	return string(e)
}

func usageName(run domain.RunID) string { return "nexus-usage-" + string(run) }

// usageKey identifies a report in the ConfigMap of its run: the number alone for the agent, as before the other emitters
// existed, and the emitter with its number for them, since each emitter numbers its own messages.
func usageKey(emitter domain.Emitter, seq uint64) string {
	if emitter == "" || emitter == domain.EmitterAgent {
		return fmt.Sprintf("%020d", seq)
	}
	return fmt.Sprintf("%s-%020d", emitter, seq)
}

func (u *UsageConfigMaps) Append(ctx context.Context, cons domain.Consumption) error {
	data, err := json.Marshal(row{
		Run: string(cons.Run), Project: string(cons.Project), Emitter: rowEmitter(cons.Emitter), Seq: cons.Seq, Step: cons.Step, Provider: cons.Provider, Model: cons.Model,
		Total: cons.Total, Input: cons.Input, Output: cons.Output, Cache: cons.Cache, BreakdownKnown: cons.BreakdownKnown, At: cons.At,
	})
	if err != nil {
		return &UsageError{Op: "append", Err: err}
	}
	err = retry.RetryOnConflict(retry.DefaultRetry, func() error {
		cm := &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Namespace: string(cons.Project), Name: usageName(cons.Run)}}
		_, err := controllerutil.CreateOrUpdate(ctx, u.c, cm, func() error {
			cm.Labels = map[string]string{UsageLabel: "true"}
			if cm.Data == nil {
				cm.Data = map[string]string{}
			}
			cm.Data[usageKey(cons.Emitter, cons.Seq)] = string(data)
			return nil
		})
		return err
	})
	if err != nil {
		return &UsageError{Op: "append", Err: err}
	}
	return nil
}

// All reads the rows of every project.
func (u *UsageConfigMaps) All(ctx context.Context) ([]domain.Consumption, error) {
	var maps corev1.ConfigMapList
	if err := u.r.List(ctx, &maps, client.MatchingLabels{UsageLabel: "true"}); err != nil {
		return nil, &UsageError{Op: "all", Err: err}
	}
	var out []domain.Consumption
	for _, cm := range maps.Items {
		out = append(out, u.decode(&cm)...)
	}
	return out, nil
}

// Between reads the ConfigMap of each listed run in the namespace of the project and keeps the rows with
// from <= At < to. A run without consumption has no ConfigMap and gives no row.
func (u *UsageConfigMaps) Between(ctx context.Context, project domain.ProjectID, runs []domain.RunID, from, to time.Time) ([]domain.Consumption, error) {
	var out []domain.Consumption
	for _, run := range runs {
		var cm corev1.ConfigMap
		err := u.r.Get(ctx, client.ObjectKey{Namespace: string(project), Name: usageName(run)}, &cm)
		if apierrors.IsNotFound(err) {
			continue
		}
		if err != nil {
			return nil, &UsageError{Op: "between", Err: err}
		}
		for _, c := range u.decode(&cm) {
			if !c.At.Before(from) && c.At.Before(to) {
				out = append(out, c)
			}
		}
	}
	return out, nil
}

// decode reads the rows of one ConfigMap. A row that cannot be read is logged and left out: it does not hide the others.
func (u *UsageConfigMaps) decode(cm *corev1.ConfigMap) []domain.Consumption {
	var out []domain.Consumption
	for key, raw := range cm.Data {
		var r row
		if err := json.Unmarshal([]byte(raw), &r); err != nil {
			u.log.Warn("a consumption row is left out because it cannot be read", "project", cm.Namespace, "configmap", cm.Name, "key", key)
			continue
		}
		out = append(out, domain.NewConsumption(domain.Consumption{
			Run: domain.RunID(r.Run), Project: domain.ProjectID(r.Project), Emitter: domain.Emitter(r.Emitter), Seq: r.Seq, Step: r.Step, Provider: r.Provider, Model: r.Model,
			Total: r.Total, Input: r.Input, Output: r.Output, Cache: r.Cache, BreakdownKnown: r.BreakdownKnown, At: r.At,
		}))
	}
	return out
}
