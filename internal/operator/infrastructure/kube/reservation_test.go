package kube_test

import (
	"testing"

	corev1 "k8s.io/api/core/v1"
	apiresource "k8s.io/apimachinery/pkg/api/resource"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	"github.com/gplanchat/susan/internal/operator/application"
	"github.com/gplanchat/susan/internal/operator/domain"
	"github.com/gplanchat/susan/internal/operator/infrastructure/kube"
)

var _ application.Reserver = (*kube.JobExecutor)(nil)

func requests(cpu, memory string) corev1.ResourceRequirements {
	return corev1.ResourceRequirements{Requests: corev1.ResourceList{
		corev1.ResourceCPU: apiresource.MustParse(cpu), corev1.ResourceMemory: apiresource.MustParse(memory),
	}}
}

func TestPodReservationSumsContainersAndSidecars(t *testing.T) {
	always := corev1.ContainerRestartPolicyAlways
	pod := corev1.PodSpec{
		InitContainers: []corev1.Container{
			{Name: "clone", Resources: corev1.ResourceRequirements{Requests: corev1.ResourceList{corev1.ResourceCPU: apiresource.MustParse("4")}}},
			{Name: "collector", RestartPolicy: &always, Resources: requests("500m", "1Gi")},
		},
		Containers: []corev1.Container{
			{Name: "agent", Resources: requests("500m", "1Gi")},
			{Name: "db", Resources: corev1.ResourceRequirements{Limits: corev1.ResourceList{
				corev1.ResourceCPU: apiresource.MustParse("1500m"), corev1.ResourceMemory: apiresource.MustParse("1Gi"),
			}}},
		},
	}

	got := kube.PodReservation(pod)

	if want := (domain.Reservation{CPUMilli: 2500, MemoryBytes: 3221225472}); got != want {
		t.Fatalf("reservation = %+v, want %+v", got, want)
	}
}

func TestJobExecutorReservation(t *testing.T) {
	cfg := jobConfig()
	cfg.Resources.Requests[corev1.ResourceMemory] = apiresource.MustParse("1Gi")
	c := fake.NewClientBuilder().Build()
	exec := kube.NewJobExecutor(c, c, cfg, &recordingTokens{})

	got, err := exec.Reservation(startSpec())

	if err != nil {
		t.Fatalf("Reservation: %v", err)
	}
	if want := (domain.Reservation{CPUMilli: 1000, MemoryBytes: 2147483648}); got != want {
		t.Fatalf("reservation = %+v, want %+v", got, want)
	}
}
