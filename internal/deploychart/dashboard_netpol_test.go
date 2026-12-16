package deploychart_test

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	"github.com/gplanchat/susan/internal/deploychart"
)

// templateLabels returns the pod template labels of a rendered Deployment.
func templateLabels(t *testing.T, objects []unstructured.Unstructured, name string) map[string]any {
	t.Helper()
	d := find(objects, "Deployment", name)
	if d == nil {
		t.Fatalf("no Deployment %s in the rendering", name)
	}
	labels, ok, err := unstructured.NestedMap(d.Object, "spec", "template", "metadata", "labels")
	if err != nil || !ok {
		t.Fatalf("Deployment %s has no pod template labels (%v)", name, err)
	}
	return labels
}

// On nexus, the dashboard pod accepts TCP 8090 from the ingress controller (Traefik, namespace ingress) and from the
// operator only. A pod of the cluster that calls the Service directly would otherwise skip the forwardAuth of the Ingress
// and write with NEXUS_DASHBOARD_SSO on. The kubelet (probes, port-forward) is not subject to the policy.
// Scenario « Policy on nexus » (spec service-sign-on, « NetworkPolicy of the dashboard pod »); the operator peer keeps the
// Service path open to the operator (« Callers that are not browsers »).
func TestTheDashboardPolicyAdmitsOnlyTheIngressControllerAndTheOperator(t *testing.T) {
	objects := render(t, nexusValues...)
	policy := find(objects, "NetworkPolicy", "nexus-dashboard")
	if policy == nil {
		t.Fatal("no NetworkPolicy nexus-dashboard with the values of nexus")
	}
	if got := policy.GetNamespace(); got != deploychart.Namespace {
		t.Errorf("namespace = %q, want %q", got, deploychart.Namespace)
	}
	spec, _, _ := unstructured.NestedMap(policy.Object, "spec")
	want := map[string]any{
		"podSelector": map[string]any{"matchLabels": map[string]any{"app.kubernetes.io/name": "nexus-dashboard"}},
		"policyTypes": []any{"Ingress"},
		"ingress": []any{map[string]any{
			"from": []any{
				map[string]any{"namespaceSelector": map[string]any{"matchLabels": map[string]any{"kubernetes.io/metadata.name": "ingress"}}},
				map[string]any{"podSelector": map[string]any{"matchLabels": map[string]any{"app.kubernetes.io/name": "nexus-operator"}}},
			},
			"ports": []any{map[string]any{"protocol": "TCP", "port": int64(8090)}},
		}},
	}
	// JSON compares the port whatever numeric type the decoder gave it.
	got, _ := json.Marshal(spec)
	wanted, _ := json.Marshal(want)
	if string(got) != string(wanted) {
		t.Errorf("spec =\n%s\nwant\n%s", got, wanted)
	}

	// The selectors follow the labels the chart gives the pods: a renamed label breaks this test, not production.
	selected, _, _ := unstructured.NestedMap(spec, "podSelector", "matchLabels")
	if dashboard := templateLabels(t, objects, "nexus-dashboard"); !reflect.DeepEqual(selected, dashboard) {
		t.Errorf("podSelector %v does not match the dashboard pod labels %v", selected, dashboard)
	}
	operatorPeer := want["ingress"].([]any)[0].(map[string]any)["from"].([]any)[1].(map[string]any)["podSelector"].(map[string]any)["matchLabels"]
	if operator := templateLabels(t, objects, "nexus-operator"); !reflect.DeepEqual(operatorPeer, operator) {
		t.Errorf("operator peer %v does not match the operator pod labels %v", operatorPeer, operator)
	}
}

// Scenario « Default values » (spec service-sign-on, « NetworkPolicy of the dashboard pod »).
func TestTheDefaultValuesRenderNoDashboardPolicy(t *testing.T) {
	if policy := find(render(t), "NetworkPolicy", "nexus-dashboard"); policy != nil {
		t.Errorf("NetworkPolicy nexus-dashboard rendered with the default values: %v", policy.Object)
	}
}

// An enabled policy without the namespace of the ingress controller would cut the Ingress off: the render fails.
// Scenario « Policy without ingress namespace » (spec service-sign-on, « NetworkPolicy of the dashboard pod »).
func TestTheDashboardPolicyWithoutIngressNamespaceFailsTheRender(t *testing.T) {
	values := filepath.Join(t.TempDir(), "values-netpol.yaml")
	if err := os.WriteFile(values, []byte("dashboard:\n  networkPolicy:\n    enabled: true\n    ingressNamespace: \"\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := deploychart.Render(chart, filepath.Join(chart, "values.yaml"), values); err == nil {
		t.Error("Render succeeded with an enabled policy and no ingress namespace, want a failure")
	}
}

// A gated project trusts the identity header of the merge: without the policy, a pod of the cluster could forge it.
// Scenarios « Gated project without the NetworkPolicy » and « Request with a forged identity header from an agent
// namespace » (spec dashboard-api, « Acceptor of the merge of a gated project »).
func TestAGatedProjectNeedsTheNetworkPolicy(t *testing.T) {
	t.Run("a gated project without the policy fails the render and names the value to set", func(t *testing.T) {
		values := filepath.Join(t.TempDir(), "values-gate.yaml")
		if err := os.WriteFile(values, []byte("gate:\n  projects: susan\ndashboard:\n  networkPolicy:\n    enabled: false\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		_, err := deploychart.Render(chart, filepath.Join(chart, "values.yaml"), values)
		if err == nil {
			t.Fatal("Render succeeded with a gated project and no NetworkPolicy, want a failure")
		}
		named := false
		for e := err; e != nil; e = errors.Unwrap(e) {
			if strings.Contains(e.Error(), "dashboard.networkPolicy.enabled") {
				named = true
			}
		}
		if !named {
			t.Errorf("Render error %v does not name dashboard.networkPolicy.enabled", err)
		}
	})

	t.Run("a gated project with the policy renders it for the ingress namespace and the operator only", func(t *testing.T) {
		values := filepath.Join(t.TempDir(), "values-gate.yaml")
		if err := os.WriteFile(values, []byte("gate:\n  projects: susan\ndashboard:\n  networkPolicy:\n    enabled: true\n    ingressNamespace: ingress\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		objects, err := deploychart.Render(chart, filepath.Join(chart, "values.yaml"), values)
		if err != nil {
			t.Fatalf("Render = %v", err)
		}
		policy := find(objects, "NetworkPolicy", "nexus-dashboard")
		if policy == nil {
			t.Fatal("no NetworkPolicy nexus-dashboard for a gated project")
		}
		ingress, _, _ := unstructured.NestedSlice(policy.Object, "spec", "ingress")
		want := []any{map[string]any{
			"from": []any{
				map[string]any{"namespaceSelector": map[string]any{"matchLabels": map[string]any{"kubernetes.io/metadata.name": "ingress"}}},
				map[string]any{"podSelector": map[string]any{"matchLabels": map[string]any{"app.kubernetes.io/name": "nexus-operator"}}},
			},
			"ports": []any{map[string]any{"protocol": "TCP", "port": 8090}},
		}}
		got, _ := json.Marshal(ingress)
		wanted, _ := json.Marshal(want)
		if string(got) != string(wanted) {
			t.Errorf("ingress =\n%s\nwant\n%s", got, wanted)
		}
	})
}
