package kube_test

import (
	"context"
	"slices"
	"testing"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	"github.com/gplanchat/susan/internal/operator/application"
	"github.com/gplanchat/susan/internal/operator/infrastructure/kube"
)

var _ application.Credentials = (*kube.SecretCredentials)(nil)

func credentialsSecret(data map[string]string) *corev1.Secret {
	s := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Namespace: "proj-a", Name: "nexus-agent-credentials"}, Data: map[string][]byte{}}
	for k, v := range data {
		s.Data[k] = []byte(v)
	}
	return s
}

func missingKeys(t *testing.T, held ...client.Object) []string {
	t.Helper()
	c := fake.NewClientBuilder().WithObjects(held...).Build()
	got, err := kube.NewSecretCredentials(c).Missing(context.Background(), "proj-a")
	mustDo(t, err)
	return got
}

func TestAProjectWithoutTheSecretMissesEveryKey(t *testing.T) {
	if got := missingKeys(t); !slices.Equal(got, []string{"anthropic-api-key", "claude-code-oauth-token", "forge-user", "forge-token"}) {
		t.Errorf("missing = %v", got)
	}
}

func TestAnEmptyKeyIsMissing(t *testing.T) {
	got := missingKeys(t, credentialsSecret(map[string]string{"anthropic-api-key": "k", "forge-user": "u", "forge-token": ""}))
	if !slices.Equal(got, []string{"claude-code-oauth-token", "forge-token"}) {
		t.Errorf("missing = %v", got)
	}
}

// One of the two credentials of the model is enough: the other one stays missing, and stops no run.
func TestACompleteSecretMissesNothing(t *testing.T) {
	if got := application.RequiredMissing(missingKeys(t, credentialsSecret(map[string]string{"anthropic-api-key": "k", "forge-user": "u", "forge-token": "t"}))); len(got) != 0 {
		t.Errorf("missing = %v", got)
	}
}

func TestTheAgentGetsTheKeyOfTheModelAndNothingElseOfTheSecret(t *testing.T) {
	job := started(t, stackSpec(environment()))
	var keys []string
	for _, e := range agentContainer(t, job).Env {
		if r := e.ValueFrom; r != nil && r.SecretKeyRef != nil && r.SecretKeyRef.Name == "nexus-agent-credentials" {
			// Each is optional: the project holds one of the two credentials of the model.
			if r.SecretKeyRef.Optional == nil || !*r.SecretKeyRef.Optional {
				t.Errorf("%s is not optional", e.Name)
			}
			keys = append(keys, e.Name+"="+r.SecretKeyRef.Key)
		}
	}
	if !slices.Equal(keys, []string{"ANTHROPIC_API_KEY=anthropic-api-key", "CLAUDE_CODE_OAUTH_TOKEN=claude-code-oauth-token"}) {
		t.Errorf("agent reads %v from the credentials", keys)
	}
}

// Scénario « Conteneur de service » : aucun volume ni variable issu du Secret d'identifiants.
func TestNoServiceContainerReadsTheCredentials(t *testing.T) {
	job := started(t, stackSpec(environment()))
	pod := job.Spec.Template.Spec
	for _, c := range append(slices.Clone(pod.InitContainers), pod.Containers...) {
		if c.Name == "agent" || c.Name == "workspace-clone" || c.Name == "workspace-push" {
			continue
		}
		for _, e := range c.Env {
			if e.ValueFrom != nil && e.ValueFrom.SecretKeyRef != nil && e.ValueFrom.SecretKeyRef.Name == "nexus-agent-credentials" {
				t.Errorf("%s reads %s", c.Name, e.Name)
			}
		}
		for _, f := range c.EnvFrom {
			if f.SecretRef != nil {
				t.Errorf("%s reads a whole Secret", c.Name)
			}
		}
	}
	for _, v := range pod.Volumes {
		if v.Secret != nil && v.Secret.SecretName == "nexus-agent-credentials" {
			t.Error("the credentials are mounted as a volume")
		}
	}
}
