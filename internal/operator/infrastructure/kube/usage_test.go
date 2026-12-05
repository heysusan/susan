package kube_test

import (
	"context"
	"errors"
	"log/slog"
	"reflect"
	"sort"
	"testing"

	corev1 "k8s.io/api/core/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	"github.com/gplanchat/susan/internal/operator/application"
	"github.com/gplanchat/susan/internal/operator/domain"
	"github.com/gplanchat/susan/internal/operator/infrastructure/kube"
)

var _ application.UsageRepository = (*kube.UsageConfigMaps)(nil)

func consumption(project, run string, seq uint64, total uint64) domain.Consumption {
	return domain.NewConsumption(domain.Consumption{
		Run: domain.RunID(run), Project: domain.ProjectID(project), Seq: seq, Step: "red", Provider: "anthropic", Model: "claude",
		Total: total, Input: total / 2, Output: total / 4, Cache: total / 4, BreakdownKnown: true, At: t0,
	})
}

func usageOn(funcs interceptor.Funcs) (*kube.UsageConfigMaps, client.Client) {
	c := fake.NewClientBuilder().WithInterceptorFuncs(funcs).Build()
	return kube.NewUsageConfigMaps(c, c, slog.New(slog.DiscardHandler)), c
}

func TestWhatWasAppendedIsReadBackAcrossProjects(t *testing.T) {
	usage, _ := usageOn(interceptor.Funcs{})
	rows := []domain.Consumption{consumption("proj-a", "run-1", 1, 100), consumption("proj-a", "run-1", 2, 200), consumption("proj-b", "run-2", 1, 400)}
	for _, row := range rows {
		mustDo(t, usage.Append(context.Background(), row))
	}

	got, err := usage.All(context.Background())

	mustDo(t, err)
	sort.Slice(got, func(i, j int) bool { return got[i].Total < got[j].Total })
	if !reflect.DeepEqual(got, rows) {
		t.Errorf("got %+v, want %+v", got, rows)
	}
}

func TestAppendingTheSameStepTwiceCountsOnce(t *testing.T) {
	usage, _ := usageOn(interceptor.Funcs{})
	row := consumption("proj-a", "run-1", 1, 100)

	mustDo(t, usage.Append(context.Background(), row))
	mustDo(t, usage.Append(context.Background(), row))
	got, err := usage.All(context.Background())

	mustDo(t, err)
	if len(got) != 1 {
		t.Errorf("got %d rows", len(got))
	}
}

func TestTheUnknownBreakdownStaysUnknown(t *testing.T) {
	usage, _ := usageOn(interceptor.Funcs{})
	row := domain.NewConsumption(domain.Consumption{Run: "run-1", Project: "proj-a", Seq: 1, Step: "red", Total: 300, At: t0})

	mustDo(t, usage.Append(context.Background(), row))
	got, _ := usage.All(context.Background())

	if len(got) != 1 || got[0].BreakdownKnown || got[0].Input != 0 || got[0].Provider != domain.UnknownLabel || got[0].Total != 300 {
		t.Errorf("got %+v", got)
	}
}

func TestEachRunKeepsItsRowsInOneConfigMapOfItsProjectThatCarriesNoSecret(t *testing.T) {
	usage, c := usageOn(interceptor.Funcs{})
	mustDo(t, usage.Append(context.Background(), consumption("proj-a", "run-1", 1, 100)))

	var maps corev1.ConfigMapList
	mustDo(t, c.List(context.Background(), &maps))

	if len(maps.Items) != 1 || maps.Items[0].Namespace != "proj-a" || maps.Items[0].Name != "nexus-usage-run-1" || maps.Items[0].Labels["nexus.dashboard/usage"] != "true" {
		t.Errorf("got %+v", maps.Items)
	}
}

func TestAConfigMapThatDoesNotHoldRowsIsLeftOutOfTheConsumption(t *testing.T) {
	usage, c := usageOn(interceptor.Funcs{})
	mustDo(t, usage.Append(context.Background(), consumption("proj-a", "run-1", 1, 100)))
	var maps corev1.ConfigMapList
	mustDo(t, c.List(context.Background(), &maps))
	maps.Items[0].Data["00000000000000000002"] = "not json"
	mustDo(t, c.Update(context.Background(), &maps.Items[0]))

	got, err := usage.All(context.Background())

	mustDo(t, err)
	if len(got) != 1 {
		t.Errorf("got %+v: a damaged row must not hide the others", got)
	}
}

func TestAClusterThatCannotAnswerGivesAUsageErrorWithItsCause(t *testing.T) {
	down := errors.New("connection refused")
	usage, _ := usageOn(interceptor.Funcs{
		Get: func(context.Context, client.WithWatch, client.ObjectKey, client.Object, ...client.GetOption) error {
			return down
		},
		List: func(context.Context, client.WithWatch, client.ObjectList, ...client.ListOption) error { return down },
	})

	appendErr := usage.Append(context.Background(), consumption("proj-a", "run-1", 1, 100))
	_, allErr := usage.All(context.Background())

	for op, err := range map[string]error{"append": appendErr, "all": allErr} {
		var failed *kube.UsageError
		if !errors.As(err, &failed) || failed.Op != op || !errors.Is(err, down) {
			t.Errorf("%s: got %v", op, err)
		}
	}
}
