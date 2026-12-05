package kube_test

import (
	"context"
	"errors"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	"github.com/gplanchat/susan/internal/operator/application"
	"github.com/gplanchat/susan/internal/operator/domain"
	"github.com/gplanchat/susan/internal/operator/infrastructure/kube"
)

var (
	_ application.ClusterModelCredential = (*kube.ClusterModelCredential)(nil)
	_ application.ProjectModels          = (*kube.ProjectModels)(nil)
	_ application.ProjectModels          = (*kube.ProjectCluster)(nil)
)

// writerOnly is the client of the manager, which reads from a cache: a Secret read through it fails the test.
func writerOnly(t *testing.T, api client.Client) client.Client {
	t.Helper()
	return interceptor.NewClient(api.(client.WithWatch), interceptor.Funcs{
		Get: func(ctx context.Context, c client.WithWatch, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
			if _, secret := obj.(*corev1.Secret); secret {
				t.Errorf("a read of %s went through the client of the manager", key)
				return errors.New("read through the client of the manager")
			}
			return c.Get(ctx, key, obj, opts...)
		},
	})
}

func clusterKeyOn(t *testing.T, api client.Client) *kube.ClusterModelCredential {
	return kube.NewClusterModelCredential(api, writerOnly(t, api), "nexus-system")
}

// chartSecret is nexus-model-credential as the chart renders it at the install: every key empty.
func chartSecret() *corev1.Secret {
	return &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Namespace: "nexus-system", Name: kube.ModelCredentialSecret},
		Data:       map[string][]byte{"anthropic-api-key": {}, "claude-code-oauth-token": {}, "updated-at": {}},
	}
}

func TestTheKeyOfTheClusterRenderedEmptyIsNotSet(t *testing.T) {
	for name, c := range map[string]*kube.ClusterModelCredential{
		"rendered": clusterKeyOn(t, fake.NewClientBuilder().WithObjects(chartSecret()).Build()),
		"absent":   clusterKeyOn(t, fake.NewClientBuilder().Build()),
	} {
		_, found, err := c.Get(context.Background())
		if err != nil || found {
			t.Errorf("%s: Get = found %v, %v; want not found", name, found, err)
		}
	}
}

func TestTheKeyOfTheClusterGoesUnderTheKeyOfItsKindWithItsDate(t *testing.T) {
	cl := fake.NewClientBuilder().WithObjects(chartSecret()).Build()
	c := clusterKeyOn(t, cl)
	at := time.Date(2026, 11, 30, 9, 0, 0, 0, time.UTC)

	mustDo(t, c.Put(context.Background(), application.ClusterModelKey{Value: "sk-ant-api03-a", UpdatedAt: at}))
	mustDo(t, c.Put(context.Background(), application.ClusterModelKey{Value: "sk-ant-oat01-b", UpdatedAt: at}))

	var secret corev1.Secret
	mustDo(t, cl.Get(context.Background(), key("nexus-system", kube.ModelCredentialSecret), &secret))
	if len(secret.Data["anthropic-api-key"]) != 0 || string(secret.Data["claude-code-oauth-token"]) != "sk-ant-oat01-b" ||
		string(secret.Data["updated-at"]) != "2026-11-30T09:00:00Z" {
		t.Errorf("data keys hold the wrong values: anthropic-api-key %d bytes, updated-at %q",
			len(secret.Data["anthropic-api-key"]), secret.Data["updated-at"])
	}
	got, found, err := c.Get(context.Background())
	mustDo(t, err)
	if !found || got.Value != "sk-ant-oat01-b" || !got.UpdatedAt.Equal(at) {
		t.Errorf("Get = found %v, updated %v; want the token of %v", found, got.UpdatedAt, at)
	}
}

// The chart creates the Secret, and the operator may not create one: without it, the chart is older than the operator.
func TestTheKeyOfTheClusterNeedsTheSecretOfTheChart(t *testing.T) {
	c := clusterKeyOn(t, fake.NewClientBuilder().Build())
	err := c.Put(context.Background(), application.ClusterModelKey{Value: "sk-ant-api03-a", UpdatedAt: time.Now()})
	var missing *application.ModelCredentialStoreMissingError
	if !errors.As(err, &missing) || missing.Namespace != "nexus-system" || missing.Secret != kube.ModelCredentialSecret {
		t.Fatalf("err = %v, want ModelCredentialStoreMissingError naming the Secret", err)
	}
}

func TestTheSourceOfTheCredentialOfTheModelIsAnAnnotationOfTheSecretOfTheProject(t *testing.T) {
	c := fake.NewClientBuilder().Build()
	models := kube.NewProjectModels(c, writerOnly(t, c))

	state, err := models.ModelCredential(context.Background(), "park")
	mustDo(t, err)
	if state != (application.ProjectModelState{}) {
		t.Errorf("state without Secret = %+v, want empty", state)
	}

	mustDo(t, models.WriteCredentials(context.Background(), "park", map[string]string{"anthropic-api-key": "", "claude-code-oauth-token": "oat"}, application.ModelSourceCluster))
	mustDo(t, models.WriteCredentials(context.Background(), "park", map[string]string{"forge-token": "t"}, ""))

	var secret corev1.Secret
	mustDo(t, c.Get(context.Background(), key("park", kube.CredentialsSecret), &secret))
	if got := secret.Annotations[kube.ModelSourceAnnotation]; got != "cluster" || kube.ModelSourceAnnotation != "nexus.dashboard/model-credential" {
		t.Errorf("annotation %s = %q, want cluster", kube.ModelSourceAnnotation, got)
	}
	state, err = models.ModelCredential(context.Background(), "park")
	mustDo(t, err)
	if state != (application.ProjectModelState{Key: "claude-code-oauth-token", Value: "oat", Source: "cluster"}) {
		t.Errorf("state = key %q source %q, want the token from the cluster", state.Key, state.Source)
	}
}

func TestTheProjectClusterRecordsTheSourceItIsGiven(t *testing.T) {
	c := fake.NewClientBuilder().Build()
	pc := kube.NewProjectCluster(c, provisionConfig())
	mustDo(t, pc.WriteCredentials(context.Background(), "park", map[string]string{"anthropic-api-key": "k"}, application.ModelSourceProject))
	state, err := pc.ModelCredential(context.Background(), "park")
	mustDo(t, err)
	if state.Source != "project" || state.Key != "anthropic-api-key" {
		t.Errorf("state = key %q source %q, want the key of the project", state.Key, state.Source)
	}
}

type emptyConverter struct{}

func (emptyConverter) Convert(context.Context, domain.Stack) (domain.Environment, error) {
	return domain.Environment{}, nil
}

// Scenario: a new key of the cluster reaches, at its next run, a project that uses the key of the cluster, through the
// operator as Wire builds it, every Secret read through the API reader.
func TestTheOperatorBringsTheKeyOfAProjectUpToDateBeforeARunWithAStack(t *testing.T) {
	project := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Namespace: "proj-a", Name: kube.CredentialsSecret, Annotations: map[string]string{kube.ModelSourceAnnotation: "cluster"}},
		Data:       map[string][]byte{"anthropic-api-key": []byte("sk-ant-api03-old"), "forge-user": []byte("nexus-proj-a"), "forge-token": []byte("t")},
	}
	cluster := chartSecret()
	cluster.Data["claude-code-oauth-token"] = []byte("sk-ant-oat01-new")
	api := fake.NewClientBuilder().WithObjects(projectNamespace("proj-a"), project, cluster).WithStatusSubresource(statusOf()).Build()
	op, _ := kube.Wire(kube.Cluster{Reader: api, Client: writerOnly(t, api)}, kube.Parts{
		Config:   application.Config{Limits: domain.Limits{Global: 5, DefaultPerProject: 5}},
		Executor: &recordingExecutor{}, Channel: noChannel{}, Usage: noUsage{}, IDs: &fixedIDs{next: []domain.RunID{"run-1"}},
		Converter: emptyConverter{}, ModelNamespace: "nexus-system",
		Clock: func() time.Time { return t0 },
	})

	_, err := op.Request(context.Background(), application.RequestRun{Project: "proj-a", Workflow: "w", Stack: &domain.Stack{
		Compose: []string{"compose.yaml"}, Files: map[string]string{"compose.yaml": "services: {}"},
		Repository: domain.Repository{URL: "https://forge.test/p.git", Ref: "ab12cd3"},
	}})
	mustDo(t, err)

	var got corev1.Secret
	mustDo(t, api.Get(context.Background(), key("proj-a", kube.CredentialsSecret), &got))
	if _, kept := got.Data["anthropic-api-key"]; kept || string(got.Data["claude-code-oauth-token"]) != "sk-ant-oat01-new" {
		t.Errorf("the project does not hold the new token of the cluster alone (anthropic-api-key kept: %v)", kept)
	}
}
