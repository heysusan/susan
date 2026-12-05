package main

import "testing"

// The client token survives upgrades and uninstalls of the release: helm keeps its Secret, so the token stored by
// each susan client stays valid.
func TestTheClientTokenSecretIsKeptByHelm(t *testing.T) {
	for _, doc := range rendered(t) {
		meta := doc["metadata"].(map[string]any)
		if doc["kind"] != "Secret" || meta["name"] != "nexus-dashboard-client-token" {
			continue
		}
		annotations, _ := meta["annotations"].(map[string]any)
		if annotations["helm.sh/resource-policy"] != "keep" {
			t.Errorf("annotations du Secret nexus-dashboard-client-token : %v, sans helm.sh/resource-policy: keep", annotations)
		}
		return
	}
	t.Fatal("le chart ne rend aucun Secret nexus-dashboard-client-token")
}
