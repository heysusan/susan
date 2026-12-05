package kube_test

import (
	"bytes"
	"os"
	"testing"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"sigs.k8s.io/yaml"
)

// documents reads a multi-document YAML file.
func documents(t *testing.T, path string) []unstructured.Unstructured {
	t.Helper()
	data, err := os.ReadFile(path)
	mustDo(t, err)
	var out []unstructured.Unstructured
	for _, part := range bytes.Split(data, []byte("\n---")) {
		if len(bytes.TrimSpace(part)) == 0 {
			continue
		}
		var obj map[string]any
		mustDo(t, yaml.UnmarshalStrict(part, &obj))
		if len(obj) > 0 {
			out = append(out, unstructured.Unstructured{Object: obj})
		}
	}
	return out
}

func TestTheClusterQueueCarriesTheGlobalCeilingOnCPUAndMemory(t *testing.T) {
	var queue, flavor *unstructured.Unstructured
	docs := rendered(t)
	for i := range docs {
		switch docs[i].GetKind() {
		case "ClusterQueue":
			queue = &docs[i]
		case "ResourceFlavor":
			flavor = &docs[i]
		}
	}
	if queue == nil || flavor == nil {
		t.Fatalf("got %d documents, want a ClusterQueue and a ResourceFlavor", len(docs))
	}
	if queue.GetAPIVersion() != "kueue.x-k8s.io/v1beta2" || queue.GetName() != "nexus-cq" {
		t.Errorf("got %s %q, the provisioner points the LocalQueues to nexus-cq", queue.GetAPIVersion(), queue.GetName())
	}
	// Every project namespace is admitted: the namespace label is the operator's, not the queue's.
	if selector, found, _ := unstructured.NestedMap(queue.Object, "spec", "namespaceSelector"); !found || len(selector) != 0 {
		matchLabels, _, _ := unstructured.NestedStringMap(selector, "matchLabels")
		if matchLabels["nexus.dashboard/project"] != "true" {
			t.Errorf("got namespace selector %v, want the project label or no restriction", selector)
		}
	}
	groups, _, _ := unstructured.NestedSlice(queue.Object, "spec", "resourceGroups")
	if len(groups) != 1 {
		t.Fatalf("got %d resource groups", len(groups))
	}
	group := groups[0].(map[string]any)
	covered, _, _ := unstructured.NestedStringSlice(group, "coveredResources")
	if len(covered) != 2 || covered[0] != "cpu" || covered[1] != "memory" {
		t.Errorf("got covered resources %v", covered)
	}
	flavors := group["flavors"].([]any)
	if name := flavors[0].(map[string]any)["name"]; name != flavor.GetName() {
		t.Errorf("the queue uses the flavor %v, the manifest defines %q", name, flavor.GetName())
	}
	for _, r := range flavors[0].(map[string]any)["resources"].([]any) {
		if quota := r.(map[string]any)["nominalQuota"]; quota == nil || quota == "" {
			t.Errorf("a resource has no nominal quota: %v", r)
		}
	}
}
