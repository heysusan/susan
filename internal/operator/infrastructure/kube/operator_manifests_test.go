package kube_test

import (
	"path/filepath"
	"strings"
	"sync"
	"testing"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"

	"github.com/gplanchat/susan/internal/deploychart"
)

const chartDir = "../../../../deploy/helm/nexus-factory"

var (
	chartOnce    sync.Once
	chartObjects []unstructured.Unstructured
	chartErr     error
)

// rendered is what the chart nexus-factory deploys with its default values, rendered once for all the tests.
func rendered(t *testing.T) []unstructured.Unstructured {
	t.Helper()
	chartOnce.Do(func() { chartObjects, chartErr = deploychart.Render(chartDir) })
	mustDo(t, chartErr)
	return chartObjects
}

// find returns the object of a kind and name that the chart deploys.
func find(t *testing.T, kind, name string) unstructured.Unstructured {
	t.Helper()
	for _, doc := range rendered(t) {
		if doc.GetKind() == kind && doc.GetName() == name {
			return doc
		}
	}
	t.Fatalf("the chart renders no %s named %s", kind, name)
	return unstructured.Unstructured{}
}

func decode[T any](t *testing.T, doc unstructured.Unstructured, into *T) {
	t.Helper()
	mustDo(t, runtime.DefaultUnstructuredConverter.FromUnstructured(doc.Object, into))
}

func TestTheOperatorRunsAsItsOwnServiceAccountInItsNamespace(t *testing.T) {
	account := find(t, "ServiceAccount", "nexus-operator")
	var binding rbacv1.ClusterRoleBinding
	decode(t, find(t, "ClusterRoleBinding", "nexus-operator"), &binding)

	if account.GetNamespace() != "nexus-system" {
		t.Errorf("got namespace %q", account.GetNamespace())
	}
	if len(binding.Subjects) != 1 || binding.Subjects[0].Name != "nexus-operator" || binding.Subjects[0].Namespace != "nexus-system" ||
		binding.RoleRef.Kind != "ClusterRole" || binding.RoleRef.Name != "nexus-operator" {
		t.Errorf("got %+v", binding)
	}
}

// The operator reads Secrets through the Role of each project namespace. A cluster-wide right on Secrets would give it
// the credentials of every namespace.
func TestTheClusterRoleNeverGrantsSecretsAndNeverUsesAWildcard(t *testing.T) {
	var role rbacv1.ClusterRole
	decode(t, find(t, "ClusterRole", "nexus-operator"), &role)

	for _, rule := range role.Rules {
		for _, resource := range rule.Resources {
			if resource == "secrets" || resource == "*" {
				t.Errorf("the rule %+v grants %q at the cluster scope", rule, resource)
			}
		}
		for _, verb := range append(append([]string{}, rule.Verbs...), rule.APIGroups...) {
			if verb == "*" {
				t.Errorf("the rule %+v has a wildcard", rule)
			}
		}
	}
}

func TestTheClusterRoleGrantsWhatTheControllerReadsAcrossNamespaces(t *testing.T) {
	var role rbacv1.ClusterRole
	decode(t, find(t, "ClusterRole", "nexus-operator"), &role)
	granted := map[string]map[string]bool{}
	for _, rule := range role.Rules {
		for _, group := range rule.APIGroups {
			for _, resource := range rule.Resources {
				key := group + "/" + resource
				if granted[key] == nil {
					granted[key] = map[string]bool{}
				}
				for _, verb := range rule.Verbs {
					granted[key][verb] = true
				}
			}
		}
	}

	for key, verbs := range map[string][]string{
		"nexus.dashboard/workflowruns":        {"get", "list", "watch"},
		"nexus.dashboard/workflowruns/status": {"get", "update"},
		"/namespaces":                         {"get"},
		"batch/jobs":                          {"get", "list", "watch"},
		"/pods":                               {"list"},
		"/configmaps":                         {"list"},
		"/persistentvolumeclaims":             {"list"},
		"coordination.k8s.io/leases":          {"get", "create", "update"},
	} {
		for _, verb := range verbs {
			if !granted[key][verb] {
				t.Errorf("the ClusterRole does not grant %s on %s", verb, key)
			}
		}
	}
	if granted["nexus.dashboard/workflowruns"]["delete"] || granted["nexus.dashboard/workflowruns"]["create"] {
		t.Error("the operator creates and deletes no WorkflowRun: its clients do")
	}
}

func TestTheDeploymentRunsWithoutPrivilegesAndKeepsItsSecretsInFiles(t *testing.T) {
	var deployment appsv1.Deployment
	decode(t, find(t, "Deployment", "nexus-operator"), &deployment)
	pod := deployment.Spec.Template.Spec

	if pod.ServiceAccountName != "nexus-operator" || deployment.Namespace != "nexus-system" || len(pod.Containers) != 1 {
		t.Fatalf("got account %q namespace %q, %d containers", pod.ServiceAccountName, deployment.Namespace, len(pod.Containers))
	}
	c := pod.Containers[0]
	sc := c.SecurityContext
	if sc == nil || sc.RunAsNonRoot == nil || !*sc.RunAsNonRoot || sc.ReadOnlyRootFilesystem == nil || !*sc.ReadOnlyRootFilesystem ||
		sc.AllowPrivilegeEscalation == nil || *sc.AllowPrivilegeEscalation || sc.Capabilities == nil || len(sc.Capabilities.Drop) != 1 || sc.Capabilities.Drop[0] != "ALL" {
		t.Errorf("got security context %+v", sc)
	}
	if c.Image == "" || strings.HasSuffix(c.Image, ":latest") {
		t.Errorf("the image %q must carry a version", c.Image)
	}
	env := map[string]corev1.EnvVar{}
	for _, e := range c.Env {
		env[e.Name] = e
	}
	for _, name := range []string{"NEXUS_OPERATOR_COLLECTOR_IMAGE", "NEXUS_OPERATOR_ENDPOINT", "NEXUS_OPERATOR_GRPC_CERT", "NEXUS_OPERATOR_GRPC_KEY", "NEXUS_OPERATOR_GRPC_CA", "NEXUS_OPERATOR_TOKEN_KEY_FILE", "NEXUS_OPERATOR_API_CERT", "NEXUS_OPERATOR_API_KEY", "NEXUS_OPERATOR_API_TOKEN_FILE"} {
		if env[name].Value == "" {
			t.Errorf("the variable %s is not set", name)
		}
	}
	mounted := map[string]bool{}
	for _, v := range pod.Volumes {
		if v.Secret != nil {
			mounted[v.Secret.SecretName] = true
		}
		if v.Projected != nil { // the chart gathers the certificate of the API and its token in one volume
			for _, source := range v.Projected.Sources {
				if source.Secret != nil {
					mounted[source.Secret.Name] = true
				}
			}
		}
	}
	for _, secret := range []string{"nexus-operator-token-key", "nexus-operator-grpc", "nexus-operator-api"} {
		if !mounted[secret] {
			t.Errorf("the Secret %s is not mounted", secret)
		}
	}
	for _, m := range c.VolumeMounts {
		if !m.ReadOnly && m.Name != "tmp" {
			t.Errorf("the mount %s is writable", m.Name)
		}
	}
}

// Spec operator-engine : l'opérateur ne démarre pas sans son moteur, que ses manifestes doivent donc poser.
func TestTheManifestsOfTheOperatorSetTheKubernetesEngine(t *testing.T) {
	var deployment appsv1.Deployment
	decode(t, find(t, "Deployment", "nexus-operator"), &deployment)
	engine := ""
	for _, e := range deployment.Spec.Template.Spec.Containers[0].Env {
		if e.Name == "NEXUS_OPERATOR_ENGINE" {
			engine = e.Value
		}
	}
	if engine != "kubernetes" {
		t.Errorf("the chart sets NEXUS_OPERATOR_ENGINE to %q, want kubernetes", engine)
	}
}

func TestTheControlPlaneIsReachableOnTheEndpointTheAgentsDial(t *testing.T) {
	var service corev1.Service
	decode(t, find(t, "Service", "nexus-control-plane"), &service)
	var deployment appsv1.Deployment
	decode(t, find(t, "Deployment", "nexus-operator"), &deployment)

	endpoint := ""
	for _, e := range deployment.Spec.Template.Spec.Containers[0].Env {
		if e.Name == "NEXUS_OPERATOR_ENDPOINT" {
			endpoint = e.Value
		}
	}
	if len(service.Spec.Ports) != 1 || service.Spec.Ports[0].Port != 7443 || endpoint != "nexus-control-plane.nexus-system.svc:7443" {
		t.Errorf("got ports %+v, endpoint %q", service.Spec.Ports, endpoint)
	}
}

func TestTheKueueMetricsAreScrapedWithTheTokenOfPrometheus(t *testing.T) {
	monitor := find(t, "ServiceMonitor", "kueue-controller-manager-metrics")
	binding := find(t, "ClusterRoleBinding", "nexus-prometheus-kueue-metrics")

	if monitor.GetNamespace() != "kueue-system" || monitor.GetAPIVersion() != "monitoring.coreos.com/v1" {
		t.Errorf("got %s in %s", monitor.GetAPIVersion(), monitor.GetNamespace())
	}
	// The visibility and webhook services carry the same control-plane label: only the metrics service is scraped.
	if selector, _, _ := unstructured.NestedStringMap(monitor.Object, "spec", "selector", "matchLabels"); selector["app.kubernetes.io/component"] != "metrics-service" {
		t.Errorf("got selector %v", selector)
	}
	endpoints, _, _ := unstructured.NestedSlice(monitor.Object, "spec", "endpoints")
	if len(endpoints) != 1 {
		t.Fatalf("got %d endpoints", len(endpoints))
	}
	endpoint := endpoints[0].(map[string]any)
	if endpoint["scheme"] != "https" || endpoint["bearerTokenFile"] != "/var/run/secrets/kubernetes.io/serviceaccount/token" {
		t.Errorf("got endpoint %v", endpoint)
	}
	if ref, _, _ := unstructured.NestedString(binding.Object, "roleRef", "name"); ref != "kueue-metrics-reader" {
		t.Errorf("the binding gives %q, want kueue-metrics-reader", ref)
	}
}

func TestTheOperatorMetricsAreScraped(t *testing.T) {
	monitor := find(t, "ServiceMonitor", "nexus-operator")

	selector, _, _ := unstructured.NestedStringMap(monitor.Object, "spec", "selector", "matchLabels")
	if monitor.GetNamespace() != "nexus-system" || selector["app.kubernetes.io/name"] != "nexus-operator" {
		t.Errorf("got %s with selector %v", monitor.GetNamespace(), selector)
	}
}

func TestTheAPIIsExposedOnItsOwnServiceApartFromTheControlPlane(t *testing.T) {
	var service corev1.Service
	decode(t, find(t, "Service", "nexus-operator-api"), &service)

	if len(service.Spec.Ports) != 1 || service.Spec.Ports[0].Port != 8443 || service.Namespace != "nexus-system" {
		t.Errorf("got %+v", service.Spec.Ports)
	}
}

// Only the elected leader serves the agents: the sessions of the control plane live in its memory. A follower must not
// receive traffic, so the Service routes to the pods that report ready, and only the leader does.
func TestOnlyTheLeaderIsReadyToReceiveTheAgents(t *testing.T) {
	var deployment appsv1.Deployment
	decode(t, find(t, "Deployment", "nexus-operator"), &deployment)

	probe := deployment.Spec.Template.Spec.Containers[0].ReadinessProbe
	if probe == nil || probe.HTTPGet == nil || probe.HTTPGet.Path != "/readyz" || probe.HTTPGet.Port.IntValue() != 8081 {
		t.Errorf("got readiness probe %+v", probe)
	}
}

// A pod is ready only if it is the leader, so a rolling update that waits for a new pod to be ready before it stops an
// old one never ends. The Deployment replaces its pods together.
func TestTheOperatorPodsAreReplacedTogether(t *testing.T) {
	var deployment appsv1.Deployment
	decode(t, find(t, "Deployment", "nexus-operator"), &deployment)

	if deployment.Spec.Strategy.Type != appsv1.RecreateDeploymentStrategyType {
		t.Errorf("got strategy %+v", deployment.Spec.Strategy)
	}
}

// runtime.image is checked in the registry of the cluster: the values of the nexus cluster name it and its address inside the
// cluster; by default, nothing is checked.
func TestTheOperatorChecksTheImagesInTheRegistryTheNodesPullFrom(t *testing.T) {
	envOf := func(objects []unstructured.Unstructured) map[string]string {
		for _, o := range objects {
			if o.GetKind() == "Deployment" && o.GetName() == "nexus-operator" {
				var d appsv1.Deployment
				decode(t, o, &d)
				out := map[string]string{}
				for _, e := range d.Spec.Template.Spec.Containers[0].Env {
					out[e.Name] = e.Value
				}
				return out
			}
		}
		t.Fatal("no nexus-operator Deployment")
		return nil
	}
	def := envOf(rendered(t))
	if _, ok := def["NEXUS_OPERATOR_REGISTRY"]; ok {
		t.Errorf("default values set the registry: %v", def["NEXUS_OPERATOR_REGISTRY"])
	}
	objects, err := deploychart.Render(chartDir, filepath.Join(chartDir, "values.yaml"), filepath.Join(chartDir, "values-nexus.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	nexus := envOf(objects)
	if nexus["NEXUS_OPERATOR_REGISTRY"] != "localhost:32000" || nexus["NEXUS_OPERATOR_REGISTRY_URL"] != "http://registry.container-registry.svc:5000" {
		t.Errorf("registry = %q at %q", nexus["NEXUS_OPERATOR_REGISTRY"], nexus["NEXUS_OPERATOR_REGISTRY_URL"])
	}
}
