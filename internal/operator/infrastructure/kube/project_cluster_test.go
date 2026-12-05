package kube_test

import (
	"context"
	"errors"
	"testing"

	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	"github.com/gplanchat/susan/internal/operator/application"
	"github.com/gplanchat/susan/internal/operator/domain"
	"github.com/gplanchat/susan/internal/operator/infrastructure/kube"
)

var _ application.ProjectCluster = (*kube.ProjectCluster)(nil)

var certificateKind = schema.GroupVersionKind{Group: "cert-manager.io", Version: "v1", Kind: "Certificate"}

// The certificate step: the client certificate of the agents, issued by the authority of the cluster (task 2.4).
func TestTheCertificateStepAsksForTheClientCertificateOfTheAgents(t *testing.T) {
	cfg := provisionConfig()
	cfg.Issuer = "nexus-ca"
	c := fake.NewClientBuilder().Build()
	pc := kube.NewProjectCluster(c, cfg)
	mustDo(t, pc.Ensure(context.Background(), "park", domain.StepNamespace))
	mustDo(t, pc.Ensure(context.Background(), "park", domain.StepCertificate))
	mustDo(t, pc.Ensure(context.Background(), "park", domain.StepCertificate))

	cert := unstructured.Unstructured{}
	cert.SetGroupVersionKind(certificateKind)
	mustDo(t, c.Get(context.Background(), key("park", "nexus-collector-tls"), &cert))
	for path, want := range map[string]string{"secretName": "nexus-collector-tls", "commonName": "agent-park"} {
		if got, _, _ := unstructured.NestedString(cert.Object, "spec", path); got != want {
			t.Errorf("spec.%s = %q, want %q", path, got, want)
		}
	}
	if got, _, _ := unstructured.NestedString(cert.Object, "spec", "issuerRef", "name"); got != "nexus-ca" {
		t.Errorf("issuer = %q, want nexus-ca", got)
	}
	if got, _, _ := unstructured.NestedStringSlice(cert.Object, "spec", "usages"); len(got) != 2 || got[0] != "client auth" {
		t.Errorf("usages = %v, want client auth and digital signature", got)
	}
}

// Scenario « Namespace étranger » seen from the cluster, and the namespace that new-project.sh marked.
func TestTheProjectClusterTellsAMarkedNamespaceFromAForeignOne(t *testing.T) {
	marked := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "park", Labels: map[string]string{kube.ProjectLabel: "true"}}}
	foreign := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "kube-system"}}
	pc := kube.NewProjectCluster(fake.NewClientBuilder().WithObjects(marked, foreign).Build(), provisionConfig())
	for name, want := range map[domain.ProjectID][2]bool{"park": {true, true}, "kube-system": {true, false}, "new": {false, false}} {
		exists, isProject, err := pc.Namespace(context.Background(), name)
		mustDo(t, err)
		if exists != want[0] || isProject != want[1] {
			t.Errorf("Namespace(%s) = %v, %v; want %v", name, exists, isProject, want)
		}
	}
}

// The credentials step merges keys into the Secret and keeps the ones it is not given (task 3.5).
func TestWriteCredentialsMergesKeysIntoTheSecret(t *testing.T) {
	c := fake.NewClientBuilder().Build()
	pc := kube.NewProjectCluster(c, provisionConfig())
	mustDo(t, pc.WriteCredentials(context.Background(), "park", map[string]string{"anthropic-api-key": "k1"}, ""))
	mustDo(t, pc.WriteCredentials(context.Background(), "park", map[string]string{"forge-user": "nexus-park", "forge-token": "t1"}, ""))

	var secret corev1.Secret
	mustDo(t, c.Get(context.Background(), key("park", kube.CredentialsSecret), &secret))
	for k, want := range map[string]string{"anthropic-api-key": "k1", "forge-user": "nexus-park", "forge-token": "t1"} {
		if got := string(secret.Data[k]); got != want {
			t.Errorf("%s = %q, want %q", k, got, want)
		}
	}
	missing, err := pc.Missing(context.Background(), "park")
	mustDo(t, err)
	if len(application.RequiredMissing(missing)) != 0 {
		t.Errorf("Missing = %v, want none that stops a run", missing)
	}
}

// An empty value removes a key: the credential of the model given replaces the other one.
func TestAnEmptyValueRemovesAKeyOfTheSecret(t *testing.T) {
	c := fake.NewClientBuilder().Build()
	pc := kube.NewProjectCluster(c, provisionConfig())
	mustDo(t, pc.WriteCredentials(context.Background(), "park", map[string]string{"anthropic-api-key": "k1"}, ""))
	mustDo(t, pc.WriteCredentials(context.Background(), "park", map[string]string{"anthropic-api-key": "", "claude-code-oauth-token": "oat"}, ""))
	var secret corev1.Secret
	mustDo(t, c.Get(context.Background(), key("park", kube.CredentialsSecret), &secret))
	if _, ok := secret.Data["anthropic-api-key"]; ok || string(secret.Data["claude-code-oauth-token"]) != "oat" {
		t.Errorf("data = %v", secret.Data)
	}
}

// nexus-exec relays the commands of a run to the containers of its services through the API of the cluster (pods/exec): the
// network policy of a project opens the addresses of the API server, read from the Endpoints of the Service kubernetes,
// each alone and on its port only.
func TestThePolicyOpensTheAPIServerForNexusExec(t *testing.T) {
	endpoints := &corev1.Endpoints{ObjectMeta: metav1.ObjectMeta{Namespace: "default", Name: "kubernetes"},
		Subsets: []corev1.EndpointSubset{{
			Addresses: []corev1.EndpointAddress{{IP: "192.168.79.11"}, {IP: "192.168.1.135"}},
			Ports:     []corev1.EndpointPort{{Name: "https", Port: 16443}},
		}}}
	c := fake.NewClientBuilder().WithObjects(endpoints).Build()
	pc := kube.NewProjectCluster(c, provisionConfig())
	mustDo(t, pc.Ensure(context.Background(), "park", domain.StepNamespace))
	mustDo(t, pc.Ensure(context.Background(), "park", domain.StepPolicy))
	var policy networkingv1.NetworkPolicy
	mustDo(t, c.Get(context.Background(), key("park", "nexus-egress"), &policy))
	opened := map[string]int32{}
	for _, rule := range policy.Spec.Egress {
		for _, to := range rule.To {
			if to.IPBlock != nil && len(rule.Ports) == 1 && rule.Ports[0].Port != nil {
				opened[to.IPBlock.CIDR] = rule.Ports[0].Port.IntVal
			}
		}
	}
	for _, cidr := range []string{"192.168.79.11/32", "192.168.1.135/32"} {
		if opened[cidr] != 16443 {
			t.Errorf("%s: port %d, want 16443 (opened: %v)", cidr, opened[cidr], opened)
		}
	}
}

var projectKind = schema.GroupVersionKind{Group: "nexus.dashboard", Version: "v1alpha1", Kind: "Project"}

func projectResource(t *testing.T, name, repository string) *unstructured.Unstructured {
	obj := &unstructured.Unstructured{}
	obj.SetGroupVersionKind(projectKind)
	obj.SetName(name)
	mustDo(t, unstructured.SetNestedField(obj.Object, repository, "spec", "repository"))
	return obj
}

func readProject(t *testing.T, c client.Client, name string) *unstructured.Unstructured {
	t.Helper()
	obj := &unstructured.Unstructured{}
	obj.SetGroupVersionKind(projectKind)
	mustDo(t, c.Get(context.Background(), client.ObjectKey{Name: name}, obj))
	return obj
}

// A project without Project resource has no recorded repository (task 2.2.1).
func TestProjectRepositoryAbsent(t *testing.T) {
	pc := kube.NewProjectCluster(fake.NewClientBuilder().Build(), provisionConfig())
	repository, found, err := pc.Repository(context.Background(), "park")
	if repository != "" || found || err != nil {
		t.Errorf("Repository = %q, %v, %v; want \"\", false, nil", repository, found, err)
	}
}

// Scenario « Repository of another name »: the Project resource park holds gplanchat/park-app.
func TestProjectRepositoryRecordedThenRead(t *testing.T) {
	c := fake.NewClientBuilder().Build()
	pc := kube.NewProjectCluster(c, provisionConfig())
	recorded, err := pc.RecordRepository(context.Background(), "park", "gplanchat/park-app")
	mustDo(t, err)
	if recorded != "gplanchat/park-app" {
		t.Errorf("RecordRepository = %q, want gplanchat/park-app", recorded)
	}

	obj := readProject(t, c, "park")
	if got, _, _ := unstructured.NestedString(obj.Object, "spec", "repository"); got != "gplanchat/park-app" {
		t.Errorf("spec.repository = %q, want gplanchat/park-app", got)
	}
	if obj.GetNamespace() != "" {
		t.Errorf("namespace = %q, want none (cluster-scoped)", obj.GetNamespace())
	}

	repository, found, err := pc.Repository(context.Background(), "park")
	mustDo(t, err)
	if repository != "gplanchat/park-app" || !found {
		t.Errorf("Repository = %q, %v; want gplanchat/park-app, true", repository, found)
	}
}

// Two preparations at once: the creation meets an existing resource and returns the repository it holds, unchanged.
func TestProjectRepositoryRecordMeetsAnExistingResource(t *testing.T) {
	c := fake.NewClientBuilder().WithObjects(projectResource(t, "park", "gplanchat/park-app")).Build()
	pc := kube.NewProjectCluster(c, provisionConfig())
	recorded, err := pc.RecordRepository(context.Background(), "park", "gplanchat/other")
	mustDo(t, err)
	if recorded != "gplanchat/park-app" {
		t.Errorf("RecordRepository = %q, want gplanchat/park-app", recorded)
	}
	if got, _, _ := unstructured.NestedString(readProject(t, c, "park").Object, "spec", "repository"); got != "gplanchat/park-app" {
		t.Errorf("spec.repository = %q, want gplanchat/park-app unchanged", got)
	}
}

// An API error on the read is a *kube.RepositoryError whose cause is that error.
func TestProjectRepositoryAPIErrorIsWrapped(t *testing.T) {
	boom := errors.New("api down")
	c := fake.NewClientBuilder().WithInterceptorFuncs(interceptor.Funcs{
		Get: func(context.Context, client.WithWatch, client.ObjectKey, client.Object, ...client.GetOption) error {
			return boom
		},
	}).Build()
	pc := kube.NewProjectCluster(c, provisionConfig())
	_, _, err := pc.Repository(context.Background(), "park")
	var repoErr *kube.RepositoryError
	if !errors.As(err, &repoErr) || !errors.Is(err, boom) {
		t.Errorf("err = %v, want a *kube.RepositoryError whose cause is the API error", err)
	}
}
