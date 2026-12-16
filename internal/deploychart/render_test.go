package deploychart_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	utilyaml "k8s.io/apimachinery/pkg/util/yaml"
	"sigs.k8s.io/yaml"

	"github.com/gplanchat/susan/internal/deploychart"
)

const chart = "../../deploy/helm/nexus-factory"

const valuesNexus = "../../../nexus/deploy/values-nexus.yaml"

func render(t *testing.T, values ...string) []unstructured.Unstructured {
	t.Helper()
	objects, err := deploychart.Render(chart, values...)
	if err != nil {
		t.Fatalf("Render = %v", err)
	}
	return objects
}

func TestTheChartRendersWithTheValuesOfTheNexusCluster(t *testing.T) {
	objects := render(t, filepath.Join(chart, "values.yaml"), valuesNexus)
	kinds := map[string]int{}
	for _, o := range objects {
		kinds[o.GetKind()]++
	}
	for _, kind := range []string{"Deployment", "Service", "ServiceAccount", "Role", "Certificate"} {
		if kinds[kind] == 0 {
			t.Errorf("no %s in the rendering : %v", kind, kinds)
		}
	}
}

// key names an object by its kind and its name: the old manifests and the chart do not always set the same namespace.
func key(o unstructured.Unstructured) string { return o.GetKind() + "/" + o.GetName() }

// The old manifests of deploy/ (tasks 3.1 and 3.2 of scripts-under-nexus-commands): every object they held, the chart
// renders too. They are removed; the test stays for a branch that still carries one.
func TestTheChartRendersEveryObjectOfTheOldManifests(t *testing.T) {
	// The namespace of the release is created by helm upgrade --install --create-namespace, not by a template.
	rendered := map[string]bool{"Namespace/" + deploychart.Namespace: true}
	for _, values := range [][]string{nil, {valuesNexus}} {
		for _, o := range render(t, values...) {
			rendered[key(o)] = true
		}
	}
	var missing []string
	for _, file := range []string{
		"operator/deployment.yaml", "operator/monitoring.yaml", "operator/rbac.yaml",
		"dashboard/deployment.yaml", "dashboard/ingress.yaml", "forgejo/forgejo.yaml", "kueue/clusterqueue.yaml", "pki.yaml",
	} {
		path := filepath.Join("../../deploy", file)
		raw, err := os.ReadFile(path) // #nosec G304 -- manifest of the repository
		if os.IsNotExist(err) {
			continue // already removed: the chart covered it
		}
		if err != nil {
			t.Fatal(err)
		}
		decoder := utilyaml.NewYAMLOrJSONDecoder(strings.NewReader(string(raw)), 4096)
		for {
			var object map[string]any
			if decoder.Decode(&object) != nil {
				break
			}
			if len(object) == 0 {
				continue
			}
			o := unstructured.Unstructured{Object: object}
			if !rendered[key(o)] {
				missing = append(missing, file+": "+key(o))
			}
		}
	}
	sort.Strings(missing)
	if len(missing) > 0 {
		t.Errorf("the chart does not render %d object(s) of the old manifests :\n%s", len(missing), strings.Join(missing, "\n"))
	}
}

// Scenario « Chart rendered » (spec project-registry): the dashboard reads the projects from the operator, so the chart
// sets no list of repositories; NEXUS_DASHBOARD_REPOSITORY, the clone of the dashboard, stays.
func TestTheDashboardHasNoRepositoryList(t *testing.T) {
	d := find(render(t, filepath.Join(chart, "values.yaml"), valuesNexus), "Deployment", "nexus-dashboard")
	if d == nil {
		t.Fatal("no Deployment nexus-dashboard in the rendering")
	}
	containers, _, _ := unstructured.NestedSlice(d.Object, "spec", "template", "spec", "containers")
	initContainers, _, _ := unstructured.NestedSlice(d.Object, "spec", "template", "spec", "initContainers")
	containers = append(containers, initContainers...) // the clone init container carries NEXUS_DASHBOARD_REPOSITORY
	repository := false
	for _, c := range containers {
		env, _ := c.(map[string]any)["env"].([]any)
		for _, v := range env {
			switch v.(map[string]any)["name"] {
			case "NEXUS_DASHBOARD_REPOSITORIES":
				t.Errorf("container %v carries NEXUS_DASHBOARD_REPOSITORIES", c.(map[string]any)["name"])
			case "NEXUS_DASHBOARD_REPOSITORY":
				repository = true
				if got := v.(map[string]any)["value"]; got != "heysusan/susan-dev" {
					t.Errorf("NEXUS_DASHBOARD_REPOSITORY = %v, want heysusan/susan-dev (forge.dashboardRepository)", got)
				}
			}
		}
	}
	if !repository {
		t.Error("no NEXUS_DASHBOARD_REPOSITORY in the Deployment nexus-dashboard")
	}
}

// The clone init container reruns in a pod whose emptyDir survives: it empties /repo/project before cloning into it.
func TestTheDashboardCloneEmptiesTheRepositoryFirst(t *testing.T) {
	d := find(render(t, filepath.Join(chart, "values.yaml"), valuesNexus), "Deployment", "nexus-dashboard")
	if d == nil {
		t.Fatal("no Deployment nexus-dashboard in the rendering")
	}
	initContainers, _, _ := unstructured.NestedSlice(d.Object, "spec", "template", "spec", "initContainers")
	for _, c := range initContainers {
		if c.(map[string]any)["name"] != "clone" {
			continue
		}
		args, _ := c.(map[string]any)["args"].([]any)
		script := fmt.Sprint(args...)
		wipe, clone := strings.Index(script, "rm -rf /repo/project"), strings.Index(script, "clone --depth 1")
		if wipe < 0 || clone < 0 || wipe > clone {
			t.Errorf("the clone init container does not empty /repo/project before cloning:\n%s", script)
		}
		return
	}
	t.Fatal("no init container clone in the Deployment nexus-dashboard")
}

// The dashboard validates the change of an item in its repository on the forge: no working copy to fetch, and the clone,
// left for the workflows, is read only.
func TestTheDashboardValidatesChangesOnTheForge(t *testing.T) {
	d := find(render(t, filepath.Join(chart, "values.yaml"), valuesNexus), "Deployment", "nexus-dashboard")
	if d == nil {
		t.Fatal("no Deployment nexus-dashboard in the rendering")
	}
	containers, _, _ := unstructured.NestedSlice(d.Object, "spec", "template", "spec", "containers")
	for _, c := range containers {
		if c.(map[string]any)["name"] != "dashboard" {
			continue
		}
		env := map[string]any{}
		for _, v := range c.(map[string]any)["env"].([]any) {
			env[fmt.Sprint(v.(map[string]any)["name"])] = v.(map[string]any)["value"]
		}
		if env["NEXUS_DASHBOARD_CHANGE_SOURCE"] != "forge" {
			t.Errorf("NEXUS_DASHBOARD_CHANGE_SOURCE = %v, want forge", env["NEXUS_DASHBOARD_CHANGE_SOURCE"])
		}
		for _, name := range []string{"NEXUS_DASHBOARD_REPO_DIR", "NEXUS_DASHBOARD_REPO_FETCH", "NEXUS_DASHBOARD_REPO_HEADER_FILE", "NEXUS_DASHBOARD_REPO_PROJECT"} {
			if _, ok := env[name]; ok {
				t.Errorf("the dashboard container still sets %s", name)
			}
		}
		mounts := map[string]map[string]any{}
		for _, m := range c.(map[string]any)["volumeMounts"].([]any) {
			mounts[fmt.Sprint(m.(map[string]any)["mountPath"])] = m.(map[string]any)
		}
		if m := mounts["/repo"]; m == nil || m["readOnly"] != true {
			t.Errorf("/repo is not mounted read only in the dashboard container: %v", m)
		}
		if m := mounts["/run/nexus/clone"]; m != nil {
			t.Errorf("the clone header is still mounted in the dashboard container: %v", m)
		}
		return
	}
	t.Fatal("no container dashboard in the Deployment nexus-dashboard")
}

// Values files of the forge-volume scenarios (design, Test Strategy).
var (
	defaults   = filepath.Join(chart, "values.yaml")
	nexus      = valuesNexus
	replicated = filepath.Join("testdata", "forge-volume-replicated.yaml")
	hostpath   = filepath.Join("testdata", "forge-volume-hostpath.yaml")
	classX     = filepath.Join("testdata", "storage-class-x.yaml")
)

// find returns the object of that kind and name, or nil.
func find(objects []unstructured.Unstructured, kind, name string) *unstructured.Unstructured {
	for i := range objects {
		if objects[i].GetKind() == kind && objects[i].GetName() == name {
			return &objects[i]
		}
	}
	return nil
}

// forgejoPodSpec returns the pod spec of the Deployment forgejo.
func forgejoPodSpec(t *testing.T, scenario string, objects []unstructured.Unstructured) map[string]any {
	t.Helper()
	d := find(objects, "Deployment", "forgejo")
	if d == nil {
		t.Fatalf("%s: no Deployment forgejo in the rendering", scenario)
	}
	spec, _, _ := unstructured.NestedMap(d.Object, "spec", "template", "spec")
	return spec
}

// dataClaim returns the claim of the volume data of the Deployment forgejo.
func dataClaim(t *testing.T, scenario string, objects []unstructured.Unstructured) string {
	t.Helper()
	volumes, _ := forgejoPodSpec(t, scenario, objects)["volumes"].([]any)
	for _, v := range volumes {
		if v := v.(map[string]any); v["name"] == "data" {
			claim, _, _ := unstructured.NestedString(v, "persistentVolumeClaim", "claimName")
			return claim
		}
	}
	t.Fatalf("%s: no volume data in the Deployment forgejo", scenario)
	return ""
}

func storageClass(o *unstructured.Unstructured) (string, bool) {
	class, found, _ := unstructured.NestedString(o.Object, "spec", "storageClassName")
	return class, found
}

func TestReplicatedVolumeSelectedKeepsTheHostpathClaim(t *testing.T) {
	const scenario = "Replicated volume selected"
	pvc := find(render(t, defaults, nexus, replicated), "PersistentVolumeClaim", "forgejo-data")
	if pvc == nil {
		t.Fatalf("%s: no PVC forgejo-data", scenario)
	}
	if pvc.GetAnnotations()["helm.sh/resource-policy"] != "keep" {
		t.Errorf("%s: PVC forgejo-data annotations = %v, want helm.sh/resource-policy: keep", scenario, pvc.GetAnnotations())
	}
	if class, found := storageClass(pvc); found {
		t.Errorf("%s: PVC forgejo-data has storageClassName %q, want none", scenario, class)
	}
}

func TestDefaultValuesRenderNoReplicatedClaim(t *testing.T) {
	const scenario = "Default values"
	objects := render(t)
	if find(objects, "PersistentVolumeClaim", "forgejo-data-replicated") != nil {
		t.Errorf("%s: PVC forgejo-data-replicated rendered, want none", scenario)
	}
	if claim := dataClaim(t, scenario, objects); claim != "forgejo-data" {
		t.Errorf("%s: volume data claims %q, want forgejo-data", scenario, claim)
	}
}

func TestValuesOfNexusWithTheHostpathVolumeSelectedRenderTheReplicatedClaim(t *testing.T) {
	const scenario = "Values of nexus with the hostpath volume selected"
	objects := render(t, defaults, nexus, hostpath)
	pvc := find(objects, "PersistentVolumeClaim", "forgejo-data-replicated")
	if pvc == nil {
		t.Fatalf("%s: no PVC forgejo-data-replicated", scenario)
	}
	if ns := pvc.GetNamespace(); ns != "nexus-forge" {
		t.Errorf("%s: PVC forgejo-data-replicated namespace = %q, want nexus-forge", scenario, ns)
	}
	modes, _, _ := unstructured.NestedStringSlice(pvc.Object, "spec", "accessModes")
	if len(modes) != 1 || modes[0] != "ReadWriteOnce" {
		t.Errorf("%s: PVC forgejo-data-replicated accessModes = %v, want [ReadWriteOnce]", scenario, modes)
	}
	if class, _ := storageClass(pvc); class != "longhorn" {
		t.Errorf("%s: PVC forgejo-data-replicated storageClassName = %q, want longhorn", scenario, class)
	}
	if size, _, _ := unstructured.NestedString(pvc.Object, "spec", "resources", "requests", "storage"); size != "10Gi" {
		t.Errorf("%s: PVC forgejo-data-replicated request = %q, want 10Gi", scenario, size)
	}
	if pvc.GetAnnotations()["helm.sh/resource-policy"] != "keep" {
		t.Errorf("%s: PVC forgejo-data-replicated annotations = %v, want helm.sh/resource-policy: keep", scenario, pvc.GetAnnotations())
	}
	if claim := dataClaim(t, scenario, objects); claim != "forgejo-data" {
		t.Errorf("%s: volume data claims %q, want forgejo-data", scenario, claim)
	}
}

func TestSharedStorageClassValueUnchanged(t *testing.T) {
	const scenario = "Shared storage class value unchanged"
	objects := render(t, classX)
	for _, name := range []string{"forgejo-data", "nexus-dashboard-data"} {
		pvc := find(objects, "PersistentVolumeClaim", name)
		if pvc == nil {
			t.Errorf("%s: no PVC %s", scenario, name)
			continue
		}
		if class, _ := storageClass(pvc); class != "x" {
			t.Errorf("%s: PVC %s storageClassName = %q, want x", scenario, name, class)
		}
	}
	if find(objects, "PersistentVolumeClaim", "forgejo-data-replicated") != nil {
		t.Errorf("%s: PVC forgejo-data-replicated rendered, want none", scenario)
	}
}

func TestReplicatedVolumeMounted(t *testing.T) {
	const scenario = "Replicated volume mounted"
	if claim := dataClaim(t, scenario, render(t, defaults, nexus, replicated)); claim != "forgejo-data-replicated" {
		t.Errorf("%s: volume data claims %q, want forgejo-data-replicated", scenario, claim)
	}
}

func TestReplicatedVolumeWithoutClassFailsTheRender(t *testing.T) {
	const scenario = "Replicated volume without class"
	_, err := deploychart.Render(chart, defaults, replicated)
	var renderErr *deploychart.RenderError
	if !errors.As(err, &renderErr) {
		t.Fatalf("%s: Render error = %v, want a *deploychart.RenderError", scenario, err)
	}
	if renderErr.Step != "render" {
		t.Errorf("%s: RenderError.Step = %q, want render", scenario, renderErr.Step)
	}
	cause := errors.Unwrap(renderErr)
	if cause == nil || !strings.Contains(cause.Error(), "forge.volume.replicated needs forge.volume.replicatedStorageClass") {
		t.Errorf("%s: cause = %v, want it to hold forge.volume.replicated needs forge.volume.replicatedStorageClass", scenario, cause)
	}
}

func TestSchedulingRenderedOnTheStorageNodes(t *testing.T) {
	const scenario = "Scheduling rendered"
	spec := forgejoPodSpec(t, scenario, render(t, defaults, nexus, replicated))
	terms, _, _ := unstructured.NestedSlice(spec, "affinity", "nodeAffinity", "requiredDuringSchedulingIgnoredDuringExecution", "nodeSelectorTerms")
	want := []any{map[string]any{"matchExpressions": []any{map[string]any{
		"key": "node.longhorn.io/create-default-disk", "operator": "In", "values": []any{"true"},
	}}}}
	if !reflect.DeepEqual(terms, want) {
		t.Errorf("%s: required nodeSelectorTerms = %v, want %v", scenario, terms, want)
	}
	if tolerations, found := spec["tolerations"]; found {
		t.Errorf("%s: pod spec of forgejo has tolerations %v, want none", scenario, tolerations)
	}
}

func TestHostpathVolumeWithoutSchedulingConstraint(t *testing.T) {
	const scenario = "Hostpath volume without scheduling constraint"
	spec := forgejoPodSpec(t, scenario, render(t))
	for _, field := range []string{"affinity", "tolerations"} {
		if value, found := spec[field]; found {
			t.Errorf("%s: pod spec of forgejo has %s %v, want none", scenario, field, value)
		}
	}
}

// Git over SSH on a MetalLB address (change metallb-git-ssh-ip, capability git-ssh-access).

const inventory = "../../../nexus/infra/inventory/group_vars/all/main.yml"

var nexusValues = []string{filepath.Join(chart, "values.yaml"), valuesNexus}

// sshAddresses reads forge_ssh_address from the inventory and forge.ssh.loadBalancerIP from a values file.
func sshAddresses(t *testing.T, inventoryPath, valuesPath string) (inventory, chart string) {
	t.Helper()
	var inv struct {
		ForgeSSHAddress string `json:"forge_ssh_address"`
	}
	var values struct {
		Forge struct {
			SSH struct {
				LoadBalancerIP string `json:"loadBalancerIP"`
			} `json:"ssh"`
		} `json:"forge"`
	}
	for path, into := range map[string]any{inventoryPath: &inv, valuesPath: &values} {
		raw, err := os.ReadFile(path) // #nosec G304 -- file of the repository
		if err != nil {
			t.Fatal(err)
		}
		if err := yaml.Unmarshal(raw, into); err != nil {
			t.Fatalf("%s: %v", path, err)
		}
	}
	return inv.ForgeSSHAddress, values.Forge.SSH.LoadBalancerIP
}

// sshAddressDrift returns a message when the inventory address is empty or when the chart value differs from it,
// the empty chart value included.
func sshAddressDrift(inventory, chart string) string {
	if inventory == "" {
		return "forge_ssh_address is empty in the inventory"
	}
	if chart == inventory {
		return ""
	}
	return "forge.ssh.loadBalancerIP (" + chart + ") differs from forge_ssh_address (" + inventory + ")"
}

func mustFind(t *testing.T, objects []unstructured.Unstructured, kind, name string) unstructured.Unstructured {
	t.Helper()
	for _, o := range objects {
		if o.GetKind() == kind && o.GetName() == name {
			return o
		}
	}
	t.Fatalf("no %s/%s in the rendering", kind, name)
	return unstructured.Unstructured{}
}

func sshPort(t *testing.T, service unstructured.Unstructured) map[string]any {
	t.Helper()
	ports, _, _ := unstructured.NestedSlice(service.Object, "spec", "ports")
	if len(ports) != 1 {
		t.Fatalf("forgejo-ssh has %d ports, want 1: %v", len(ports), ports)
	}
	return ports[0].(map[string]any)
}

func forgejoEnv(t *testing.T, objects []unstructured.Unstructured) map[string]any {
	t.Helper()
	deployment := mustFind(t, objects, "Deployment", "forgejo")
	containers, _, _ := unstructured.NestedSlice(deployment.Object, "spec", "template", "spec", "containers")
	for _, c := range containers {
		if c.(map[string]any)["name"] != "forgejo" {
			continue
		}
		env := map[string]any{}
		for _, e := range c.(map[string]any)["env"].([]any) {
			env[e.(map[string]any)["name"].(string)] = e.(map[string]any)["value"]
		}
		return env
	}
	t.Fatal("no container forgejo in the Deployment forgejo")
	return nil
}

func TestTheSSHServiceOfTheNexusValuesIsALoadBalancerOnItsAddress(t *testing.T) {
	_, address := sshAddresses(t, inventory, valuesNexus)
	service := mustFind(t, render(t, nexusValues...), "Service", "forgejo-ssh")
	const scenario = "Address set in the nexus values"
	if got, _, _ := unstructured.NestedString(service.Object, "spec", "type"); got != "LoadBalancer" {
		t.Errorf("%s: type = %q, want LoadBalancer", scenario, got)
	}
	if got := service.GetAnnotations()["metallb.io/loadBalancerIPs"]; got != address {
		t.Errorf("%s: annotation metallb.io/loadBalancerIPs = %q, want %q", scenario, got, address)
	}
	if got, _, _ := unstructured.NestedString(service.Object, "spec", "externalTrafficPolicy"); got != "Cluster" {
		t.Errorf("%s: externalTrafficPolicy = %q, want Cluster", scenario, got)
	}
	port := sshPort(t, service)
	if fmt.Sprint(port["port"]) != "22" || port["targetPort"] != "ssh" {
		t.Errorf("%s: port = %v, want port 22 and targetPort ssh", scenario, port)
	}
}

func TestTheSSHServiceOfTheDefaultValuesStaysANodePort(t *testing.T) {
	objects := render(t, filepath.Join(chart, "values.yaml"), "testdata/values-ssh-enabled.yaml")
	service := mustFind(t, objects, "Service", "forgejo-ssh")
	const scenario = "Default values"
	if got, _, _ := unstructured.NestedString(service.Object, "spec", "type"); got != "NodePort" {
		t.Errorf("%s: type = %q, want NodePort", scenario, got)
	}
	if got, ok := service.GetAnnotations()["metallb.io/loadBalancerIPs"]; ok {
		t.Errorf("%s: annotation metallb.io/loadBalancerIPs = %q, want none", scenario, got)
	}
	env := forgejoEnv(t, objects)
	if env["FORGEJO__server__SSH_PORT"] != "30022" {
		t.Errorf("%s: FORGEJO__server__SSH_PORT = %v, want \"30022\"", scenario, env["FORGEJO__server__SSH_PORT"])
	}
	if env["FORGEJO__server__SSH_DOMAIN"] != "forgejo.kube.home" {
		t.Errorf("%s: FORGEJO__server__SSH_DOMAIN = %v, want forgejo.kube.home", scenario, env["FORGEJO__server__SSH_DOMAIN"])
	}
}

func TestTheSSHServiceOfTheNexusValuesKeepsItsNodePort(t *testing.T) {
	port := sshPort(t, mustFind(t, render(t, nexusValues...), "Service", "forgejo-ssh"))
	if fmt.Sprint(port["port"]) != "22" || fmt.Sprint(port["nodePort"]) != "30022" {
		t.Errorf("Pinned node port: port = %v, want port 22 with nodePort 30022", port)
	}
}

func TestForgejoShowsCloneURLsOnTheGitHostAndPort22(t *testing.T) {
	env := forgejoEnv(t, render(t, nexusValues...))
	const scenario = "Env of the Forgejo container"
	if env["FORGEJO__server__SSH_DOMAIN"] != "git.nexus.kube.home" {
		t.Errorf("%s: FORGEJO__server__SSH_DOMAIN = %v, want git.nexus.kube.home", scenario, env["FORGEJO__server__SSH_DOMAIN"])
	}
	if env["FORGEJO__server__SSH_PORT"] != "22" {
		t.Errorf("%s: FORGEJO__server__SSH_PORT = %v, want \"22\"", scenario, env["FORGEJO__server__SSH_PORT"])
	}
}

func TestTheNexusSSHAddressMatchesTheInventory(t *testing.T) {
	if drift := sshAddressDrift(sshAddresses(t, inventory, valuesNexus)); drift != "" {
		t.Errorf("Values out of step: %s", drift)
	}
}

func TestTheDriftCheckNamesBothAddressesWhenTheyDiffer(t *testing.T) {
	address, other := sshAddresses(t, inventory, "testdata/values-other-ssh-address.yaml")
	drift := sshAddressDrift(address, other)
	if drift == "" || !strings.Contains(drift, "192.0.2.1") || !strings.Contains(drift, address) {
		t.Errorf("Values out of step: sshAddressDrift(%q, %q) = %q, want a message naming both", address, other, drift)
	}
}

func TestTheDriftCheckFailsOnAnEmptyChartValue(t *testing.T) {
	address, _ := sshAddresses(t, inventory, valuesNexus)
	drift := sshAddressDrift(address, "")
	if drift == "" || !strings.Contains(drift, "forge.ssh.loadBalancerIP") {
		t.Errorf("Empty chart value: sshAddressDrift(%q, \"\") = %q, want a message naming forge.ssh.loadBalancerIP", address, drift)
	}
}

const clusterObjects = "../../deploy/cluster-objects.yaml"

// clusterRoleRules reads the rules of the ClusterRole name in a multi-document YAML file, after a YAML round trip.
func clusterRoleRules(t *testing.T, path, name string) []any {
	t.Helper()
	raw, err := os.ReadFile(path) // #nosec G304 -- file of the repository
	if err != nil {
		t.Fatal(err)
	}
	decoder := utilyaml.NewYAMLOrJSONDecoder(strings.NewReader(string(raw)), 4096)
	for {
		var object map[string]any
		if decoder.Decode(&object) != nil {
			break
		}
		o := unstructured.Unstructured{Object: object}
		if len(object) != 0 && o.GetKind() == "ClusterRole" && o.GetName() == name {
			return roundTrip(t, object["rules"])
		}
	}
	t.Fatalf("no ClusterRole/%s in %s", name, path)
	return nil
}

// roundTrip marshals rules to YAML and reads them back, so that both sources compare with the same Go types.
func roundTrip(t *testing.T, rules any) []any {
	t.Helper()
	raw, err := yaml.Marshal(rules)
	if err != nil {
		t.Fatal(err)
	}
	var out []any
	if err := yaml.Unmarshal(raw, &out); err != nil {
		t.Fatal(err)
	}
	return out
}

// The operator records each project in a Project resource and lists them (design decisions 2 and 13): the ClusterRole
// nexus-operator grants get, list and create on projects and nothing else, in the chart and in deploy/cluster-objects.yaml.
func TestTheOperatorReadsAndCreatesProjectsInBothFiles(t *testing.T) {
	objects := render(t, nexusValues...)
	operator := mustFind(t, objects, "ClusterRole", "nexus-operator")
	rendered := roundTrip(t, operator.Object["rules"])

	var verbs []string
	for _, r := range rendered {
		rule, _ := r.(map[string]any)
		if !reflect.DeepEqual(rule["resources"], []any{"projects"}) {
			for _, res := range asStrings(rule["resources"]) {
				if res == "projects" {
					t.Errorf("projects shares a rule with other resources: %v", rule)
				}
			}
			continue
		}
		if !reflect.DeepEqual(rule["apiGroups"], []any{"nexus.dashboard"}) {
			t.Errorf("rule on projects outside nexus.dashboard: %v", rule)
		}
		verbs = append(verbs, asStrings(rule["verbs"])...)
	}
	sort.Strings(verbs)
	if want := []string{"create", "get", "list"}; !reflect.DeepEqual(verbs, want) {
		t.Errorf("verbs of nexus-operator on projects = %v, want %v", verbs, want)
	}

	for _, name := range []string{"nexus-operator", "nexus-operator-project"} {
		chartRules := roundTrip(t, mustFind(t, objects, "ClusterRole", name).Object["rules"])
		fileRules := clusterRoleRules(t, clusterObjects, name)
		if !reflect.DeepEqual(chartRules, fileRules) {
			t.Errorf("rules of ClusterRole %s differ between the chart and %s:\nchart: %v\nfile:  %v", name, clusterObjects, chartRules, fileRules)
		}
	}
}

func asStrings(v any) []string {
	list, _ := v.([]any)
	out := make([]string, 0, len(list))
	for _, s := range list {
		out = append(out, fmt.Sprint(s))
	}
	return out
}

// dashboardEnv returns the environment of the first container of the Deployment nexus-dashboard, by variable name.
func dashboardEnv(t *testing.T, objects []unstructured.Unstructured) map[string]any {
	t.Helper()
	return deploymentEnv(t, objects, "nexus-dashboard")
}

// deploymentEnv returns the environment of the first container of the named Deployment, by variable name.
func deploymentEnv(t *testing.T, objects []unstructured.Unstructured, name string) map[string]any {
	t.Helper()
	for _, o := range objects {
		if o.GetKind() != "Deployment" || o.GetName() != name {
			continue
		}
		containers, _, _ := unstructured.NestedSlice(o.Object, "spec", "template", "spec", "containers")
		env := map[string]any{}
		for _, e := range containers[0].(map[string]any)["env"].([]any) {
			env[e.(map[string]any)["name"].(string)] = e.(map[string]any)["value"]
		}
		return env
	}
	t.Fatalf("no Deployment %s in the rendering", name)
	return nil
}

// The rates of dashboard.costs reach the operator as its two settings, and only when they are set (design D3).
func TestTheOperatorReceivesTheRates(t *testing.T) {
	rates := []string{"NEXUS_OPERATOR_CORE_HOUR_EUR", "NEXUS_OPERATOR_GIB_HOUR_EUR"}

	t.Run("set rates reach the operator container", func(t *testing.T) {
		values := filepath.Join(t.TempDir(), "values-rates.yaml")
		if err := os.WriteFile(values, []byte("dashboard:\n  costs:\n    coreHourEur: \"0.001875\"\n    gibHourEur: \"0\"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		env := deploymentEnv(t, render(t, filepath.Join(chart, "values.yaml"), values), "nexus-operator")
		for name, want := range map[string]string{rates[0]: "0.001875", rates[1]: "0"} {
			if got, ok := env[name]; !ok || got != want {
				t.Errorf("%s = %v (present %v), want %q", name, got, ok, want)
			}
		}
	})

	t.Run("default values set neither rate", func(t *testing.T) {
		env := deploymentEnv(t, render(t), "nexus-operator")
		for _, name := range rates {
			if value, ok := env[name]; ok {
				t.Errorf("%s = %v with the default values, want it absent", name, value)
			}
		}
	})
}

// The rates of dashboard.costs reach the dashboard as its two settings, and only when they are set (design D7).
func TestTheDashboardReceivesTheRates(t *testing.T) {
	rates := []string{"NEXUS_DASHBOARD_CORE_HOUR_EUR", "NEXUS_DASHBOARD_GIB_HOUR_EUR"}

	t.Run("set rates reach the dashboard container", func(t *testing.T) {
		values := filepath.Join(t.TempDir(), "values-rates.yaml")
		if err := os.WriteFile(values, []byte("dashboard:\n  costs:\n    coreHourEur: \"0.001875\"\n    gibHourEur: \"0\"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		env := dashboardEnv(t, render(t, filepath.Join(chart, "values.yaml"), values))
		for name, want := range map[string]string{rates[0]: "0.001875", rates[1]: "0"} {
			if got, ok := env[name]; !ok || got != want {
				t.Errorf("%s = %v (present %v), want %q", name, got, ok, want)
			}
		}
	})

	t.Run("default values set neither rate", func(t *testing.T) {
		env := dashboardEnv(t, render(t))
		for _, name := range rates {
			if value, ok := env[name]; ok {
				t.Errorf("%s = %v with the default values, want it absent", name, value)
			}
		}
	})
}

// Git leaves loose objects out of core.fsync by default on Linux: a push acknowledged to the
// client can point its ref at an empty object after a crash (failover rehearsal of 2026-11-25).
func TestForgejoSyncsGitObjectsAndRefsToDisk(t *testing.T) {
	for scenario, values := range map[string][]string{
		"Default values": {filepath.Join(chart, "values.yaml")},
		"Nexus values":   nexusValues,
	} {
		env := forgejoEnv(t, render(t, values...))
		if got := env["FORGEJO__git_0X2E_config__core_0X2E_fsync"]; got != "committed" {
			t.Errorf("%s: core.fsync = %v, want committed", scenario, got)
		}
		if got := env["FORGEJO__git_0X2E_config__core_0X2E_fsyncMethod"]; got != "batch" {
			t.Errorf("%s: core.fsyncMethod = %v, want batch", scenario, got)
		}
	}
}

// nexusctlFixture holds the chart as rendered for nexus, in the projection that the precheck of nexusctl reads. nexusctl
// lives in another Go module and cannot import this package: it reads this file instead. UPDATE_NEXUSCTL_FIXTURE=1
// rewrites it.
const nexusctlFixture = "../../../nexus/cmd/nexusctl/testdata/chart-nexus-objets.json"

// nexusctlObject is the projection of a rendered object that the precheck of nexusctl reads. The chart draws random
// values (randAlphaNum, lookup without a cluster), so the fixture keeps none of the other fields.
type nexusctlObject struct {
	APIVersion string `json:"apiVersion"`
	Kind       string `json:"kind"`
	Metadata   struct {
		Name      string `json:"name"`
		Namespace string `json:"namespace"`
	} `json:"metadata"`
	Rules   []nexusctlRule `json:"rules"`
	RoleRef struct {
		Kind string `json:"kind"`
		Name string `json:"name"`
	} `json:"roleRef"`
}

type nexusctlRule struct {
	APIGroups     []string `json:"apiGroups"`
	Resources     []string `json:"resources"`
	ResourceNames []string `json:"resourceNames"`
	Verbs         []string `json:"verbs"`
}

func encodeNexusctlFixture(t *testing.T, rendered []unstructured.Unstructured) []byte {
	t.Helper()
	var out bytes.Buffer
	for _, o := range rendered {
		raw, err := json.Marshal(o.Object)
		if err != nil {
			t.Fatal(err)
		}
		var v nexusctlObject
		if err := json.Unmarshal(raw, &v); err != nil {
			t.Fatal(err)
		}
		b, err := json.MarshalIndent(v, "", "    ")
		if err != nil {
			t.Fatal(err)
		}
		out.Write(b)
		out.WriteString("\n")
	}
	return out.Bytes()
}

func TestTheNexusctlFixtureMatchesTheChartRenderedForNexus(t *testing.T) {
	got := encodeNexusctlFixture(t, render(t, filepath.Join(chart, "values.yaml"), valuesNexus))
	if os.Getenv("UPDATE_NEXUSCTL_FIXTURE") == "1" {
		if err := os.WriteFile(nexusctlFixture, got, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(nexusctlFixture)
	if err != nil {
		t.Fatalf("%v: run UPDATE_NEXUSCTL_FIXTURE=1 go test ./internal/deploychart to write it", err)
	}
	if !bytes.Equal(got, want) {
		t.Errorf("%s differs from the chart rendered for nexus: run UPDATE_NEXUSCTL_FIXTURE=1 go test ./internal/deploychart, then commit it", nexusctlFixture)
	}
}

func TestTheNexusctlFixtureEncodingIsDeterministic(t *testing.T) {
	first := encodeNexusctlFixture(t, render(t, filepath.Join(chart, "values.yaml"), valuesNexus))
	second := encodeNexusctlFixture(t, render(t, filepath.Join(chart, "values.yaml"), valuesNexus))
	if !bytes.Equal(first, second) {
		t.Error("two renders of the chart give two different fixtures: the projection keeps a random value")
	}
}

// writeValues writes a values file in a temporary folder and returns its path.
func writeValues(t *testing.T, name, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// deploymentPodSpec returns the pod spec of the named Deployment.
func deploymentPodSpec(t *testing.T, objects []unstructured.Unstructured, name string) map[string]any {
	t.Helper()
	d := find(objects, "Deployment", name)
	if d == nil {
		t.Fatalf("no Deployment %s in the rendering", name)
	}
	spec, _, _ := unstructured.NestedMap(d.Object, "spec", "template", "spec")
	return spec
}

// The operator reads the token of the gate from the Secret nexus-gate, which may not exist yet: the volume is optional,
// and a gated project then answers gate_not_configured. Only the operator knows the gated projects (spec dashboard-api,
// « Acceptor of the merge of a gated project »).
func TestTheOperatorMountsTheGateToken(t *testing.T) {
	t.Run("the operator mounts the Secret nexus-gate read-only and points at its token", func(t *testing.T) {
		pod := deploymentPodSpec(t, render(t), "nexus-operator")
		volumeName := ""
		for _, v := range pod["volumes"].([]any) {
			volume := v.(map[string]any)
			secret, ok := volume["secret"].(map[string]any)
			if !ok || secret["secretName"] != "nexus-gate" {
				continue
			}
			volumeName = volume["name"].(string)
			if secret["optional"] != true {
				t.Errorf("volume %s of the Secret nexus-gate: optional = %v, want true", volumeName, secret["optional"])
			}
		}
		if volumeName == "" {
			t.Fatal("no volume of the Secret nexus-gate in the operator pod")
		}
		container := pod["containers"].([]any)[0].(map[string]any)
		mounted := false
		for _, m := range container["volumeMounts"].([]any) {
			mount := m.(map[string]any)
			if mount["name"] != volumeName {
				continue
			}
			mounted = true
			if mount["readOnly"] != true {
				t.Errorf("mount of %s: readOnly = %v, want true", volumeName, mount["readOnly"])
			}
			if mount["mountPath"] != "/run/nexus/gate" {
				t.Errorf("mount of %s: mountPath = %v, want /run/nexus/gate", volumeName, mount["mountPath"])
			}
		}
		if !mounted {
			t.Errorf("the operator container does not mount the volume %s", volumeName)
		}
		env := deploymentEnv(t, render(t), "nexus-operator")
		if got := env["NEXUS_OPERATOR_GATE_TOKEN_FILE"]; got != "/run/nexus/gate/token" {
			t.Errorf("NEXUS_OPERATOR_GATE_TOKEN_FILE = %v, want /run/nexus/gate/token", got)
		}
	})

	t.Run("the gated projects are empty by default", func(t *testing.T) {
		env := deploymentEnv(t, render(t), "nexus-operator")
		got, ok := env["NEXUS_OPERATOR_GATE_PROJECTS"]
		if !ok || (got != "" && got != nil) {
			t.Errorf("NEXUS_OPERATOR_GATE_PROJECTS = %v (present %v), want an empty value", got, ok)
		}
	})

	t.Run("gate.projects reaches the operator", func(t *testing.T) {
		values := writeValues(t, "values-gate.yaml",
			"gate:\n  projects: susan\ndashboard:\n  networkPolicy:\n    enabled: true\n    ingressNamespace: ingress\n")
		env := deploymentEnv(t, render(t, filepath.Join(chart, "values.yaml"), values), "nexus-operator")
		if got := env["NEXUS_OPERATOR_GATE_PROJECTS"]; got != "susan" {
			t.Errorf("NEXUS_OPERATOR_GATE_PROJECTS = %v, want susan", got)
		}
	})

	t.Run("no container of the dashboard sets the gated projects", func(t *testing.T) {
		values := writeValues(t, "values-gate.yaml",
			"gate:\n  projects: susan\ndashboard:\n  networkPolicy:\n    enabled: true\n    ingressNamespace: ingress\n")
		pod := deploymentPodSpec(t, render(t, filepath.Join(chart, "values.yaml"), values), "nexus-dashboard")
		for _, field := range []string{"initContainers", "containers"} {
			list, _ := pod[field].([]any)
			for _, c := range list {
				container := c.(map[string]any)
				envList, _ := container["env"].([]any)
				for _, e := range envList {
					if name := e.(map[string]any)["name"].(string); strings.Contains(name, "GATE_PROJECTS") {
						t.Errorf("dashboard container %v sets %s", container["name"], name)
					}
				}
			}
		}
	})
}

// The dashboard checks the author of the merge of a gated project against its acceptors (spec dashboard-api,
// « Acceptor of the merge of a gated project »).
func TestTheDashboardReadsTheAcceptors(t *testing.T) {
	for scenario, tc := range map[string]struct {
		values string
		want   string
	}{
		"empty by default":       {values: "", want: ""},
		"follows gate.acceptors": {values: "gate:\n  acceptors: alice,carol\n", want: "alice,carol"},
	} {
		t.Run(scenario, func(t *testing.T) {
			files := []string{filepath.Join(chart, "values.yaml")}
			if tc.values != "" {
				files = append(files, writeValues(t, "values-acceptors.yaml", tc.values))
			}
			env := dashboardEnv(t, render(t, files...))
			got, ok := env["NEXUS_DASHBOARD_ACCEPTORS"]
			if !ok {
				t.Fatal("NEXUS_DASHBOARD_ACCEPTORS absent from the dashboard container")
			}
			if fmt.Sprint(got) != tc.want && !(tc.want == "" && got == nil) {
				t.Errorf("NEXUS_DASHBOARD_ACCEPTORS = %v, want %q", got, tc.want)
			}
		})
	}
}
