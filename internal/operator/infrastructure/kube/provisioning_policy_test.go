package kube_test

import (
	"os"
	"reflect"
	"strings"
	"testing"

	"github.com/google/cel-go/cel"
	"github.com/google/cel-go/ext"
	admissionv1 "k8s.io/api/admissionregistration/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	utilyaml "k8s.io/apimachinery/pkg/util/yaml"

	"github.com/gplanchat/susan/internal/operator/infrastructure/kube"
)

func chartObject(t *testing.T, kind, name string) unstructured.Unstructured {
	t.Helper()
	for _, o := range clusterObjects(t, kind) {
		if o.GetName() == name {
			return o
		}
	}
	t.Fatalf("the chart renders no %s %s", kind, name)
	return unstructured.Unstructured{}
}

// The ClusterRole the operator binds in each project carries exactly the rules of the code.
func TestTheProjectRoleOfTheChartCarriesTheRulesOfTheOperator(t *testing.T) {
	var role rbacv1.ClusterRole
	if err := runtime.DefaultUnstructuredConverter.FromUnstructured(chartObject(t, "ClusterRole", kube.ProjectRole).Object, &role); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(role.Rules, kube.OperatorRules()) {
		t.Errorf("rules of %s:\n got %+v\nwant %+v", kube.ProjectRole, role.Rules, kube.OperatorRules())
	}
}

// An administrator who creates the cluster objects by hand applies the same roles and policy.
func TestClusterObjectsCarryTheRolesAndThePolicyOfThePreparation(t *testing.T) {
	raw, err := os.ReadFile("../../../../deploy/cluster-objects.yaml")
	if err != nil {
		t.Fatal(err)
	}
	copies := map[string]map[string]any{}
	decoder := utilyaml.NewYAMLOrJSONDecoder(strings.NewReader(string(raw)), 4096)
	for {
		var object map[string]any
		if decoder.Decode(&object) != nil {
			break
		}
		if meta, ok := object["metadata"].(map[string]any); ok {
			copies[object["kind"].(string)+"/"+meta["name"].(string)] = object
		}
	}
	for _, kn := range [][2]string{
		{"ClusterRole", "nexus-operator"}, {"ClusterRole", kube.ProjectRole},
		{"ValidatingAdmissionPolicy", "nexus-operator-provisioning"}, {"ValidatingAdmissionPolicyBinding", "nexus-operator-provisioning"},
	} {
		rendered := chartObject(t, kn[0], kn[1]).Object
		copied := copies[kn[0]+"/"+kn[1]]
		field := "spec"
		if kn[0] == "ClusterRole" {
			field = "rules"
		}
		if copied == nil || !reflect.DeepEqual(rendered[field], copied[field]) {
			t.Errorf("%s %s differs between the chart and deploy/cluster-objects.yaml", kn[0], kn[1])
		}
	}
}

func provisioningPolicy(t *testing.T) admissionv1.ValidatingAdmissionPolicy {
	t.Helper()
	var policy admissionv1.ValidatingAdmissionPolicy
	if err := runtime.DefaultUnstructuredConverter.FromUnstructuredWithValidation(chartObject(t, "ValidatingAdmissionPolicy", "nexus-operator-provisioning").Object, &policy, true); err != nil {
		t.Fatal(err)
	}
	return policy
}

// evalPolicy answers like the API server for a request of the operator: the policy applies, then every validation holds.
func evalPolicy(t *testing.T, user, resource, operation string, object, namespace map[string]any) bool {
	t.Helper()
	policy := provisioningPolicy(t)
	env, err := cel.NewEnv(ext.Strings(), cel.Variable("object", cel.DynType), cel.Variable("oldObject", cel.DynType),
		cel.Variable("request", cel.DynType), cel.Variable("namespaceObject", cel.DynType))
	if err != nil {
		t.Fatal(err)
	}
	vars := map[string]any{
		"request":         map[string]any{"userInfo": map[string]any{"username": user}, "operation": operation, "resource": map[string]any{"resource": resource}},
		"object":          object,
		"oldObject":       object,
		"namespaceObject": namespace,
	}
	run := func(expression string) bool {
		ast, issues := env.Compile(expression)
		if issues != nil && issues.Err() != nil {
			t.Fatalf("%v\n%s", issues.Err(), expression)
		}
		program, err := env.Program(ast)
		if err != nil {
			t.Fatal(err)
		}
		out, _, err := program.Eval(vars)
		if err != nil {
			t.Fatalf("%v\n%s", err, expression)
		}
		return out.Value().(bool)
	}
	for _, c := range policy.Spec.MatchConditions {
		if !run(c.Expression) {
			return true
		}
	}
	for _, v := range policy.Spec.Validations {
		if !run(v.Expression) {
			return false
		}
	}
	return true
}

const operatorUser = "system:serviceaccount:nexus-system:nexus-operator"

var (
	projectNS = map[string]any{"metadata": map[string]any{"name": "park", "labels": map[string]any{kube.ProjectLabel: "true"}}}
	foreignNS = map[string]any{"metadata": map[string]any{"name": "kube-system"}}
)

// Scenario « Role trop large », and the objects outside a project namespace.
func TestThePolicyKeepsTheOperatorInsideTheProjects(t *testing.T) {
	queue := map[string]any{"metadata": map[string]any{"name": "runs"}}
	cases := []struct {
		name              string
		user, res, op     string
		object, namespace map[string]any
		want              bool
	}{
		{"queue of a project", operatorUser, "localqueues", "CREATE", queue, projectNS, true},
		{"queue elsewhere", operatorUser, "localqueues", "CREATE", queue, foreignNS, false},
		{"marked namespace", operatorUser, "namespaces", "CREATE", projectNS, nil, true},
		{"unmarked namespace", operatorUser, "namespaces", "UPDATE", foreignNS, nil, false},
		{"binding to the project role", operatorUser, "rolebindings", "CREATE",
			map[string]any{"roleRef": map[string]any{"kind": "ClusterRole", "name": kube.ProjectRole}}, projectNS, true},
		{"binding to a Role of the run", operatorUser, "rolebindings", "CREATE",
			map[string]any{"roleRef": map[string]any{"kind": "Role", "name": "nexus-exec-run-1"}}, projectNS, true},
		{"binding to cluster-admin", operatorUser, "rolebindings", "CREATE",
			map[string]any{"roleRef": map[string]any{"kind": "ClusterRole", "name": "cluster-admin"}}, projectNS, false},
		{"another account", "system:serviceaccount:park:default", "localqueues", "CREATE", queue, foreignNS, true},
	}
	for _, c := range cases {
		if got := evalPolicy(t, c.user, c.res, c.op, c.object, c.namespace); got != c.want {
			t.Errorf("%s: admitted = %v, want %v", c.name, got, c.want)
		}
	}
	if p := provisioningPolicy(t); p.Spec.FailurePolicy == nil || *p.Spec.FailurePolicy != admissionv1.Fail {
		t.Error("the policy must fail closed")
	}
}
