package kube_test

import (
	"context"
	"errors"
	"reflect"
	"testing"

	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	"github.com/gplanchat/susan/internal/operator/domain"
	"github.com/gplanchat/susan/internal/operator/infrastructure/kube"
)

var localQueueKind = schema.GroupVersionKind{Group: "kueue.x-k8s.io", Version: "v1beta2", Kind: "LocalQueue"}

func provisionConfig() kube.ProvisionConfig {
	return kube.ProvisionConfig{
		QueueName: "runs", ClusterQueue: "nexus-cq",
		Operator:     kube.ServiceAccountRef{Namespace: "nexus-system", Name: "nexus-operator"},
		ControlPlane: kube.ControlPlaneRef{Namespace: "nexus-system", Port: 7443},
		Forge:        kube.ForgeRef{Namespace: "nexus-forge", Port: 3000},
	}
}

func provisionerOn(funcs interceptor.Funcs, held ...client.Object) (*kube.Provisioner, client.Client) {
	c := fake.NewClientBuilder().WithObjects(held...).WithInterceptorFuncs(funcs).Build()
	return kube.NewProvisioner(c, provisionConfig()), c
}

func key(namespace, name string) client.ObjectKey {
	return client.ObjectKey{Namespace: namespace, Name: name}
}

func TestEnsureCreatesTheNamespaceTheQueueThePolicyAndTheOperatorRole(t *testing.T) {
	p, c := provisionerOn(interceptor.Funcs{})

	mustDo(t, p.Ensure(context.Background(), "proj-a"))

	var ns corev1.Namespace
	mustDo(t, c.Get(context.Background(), key("", "proj-a"), &ns))
	if ns.Labels[kube.ProjectLabel] != "true" {
		t.Errorf("the namespace is not marked as a project: %v", ns.Labels)
	}
	queue := unstructured.Unstructured{}
	queue.SetGroupVersionKind(localQueueKind)
	mustDo(t, c.Get(context.Background(), key("proj-a", "runs"), &queue))
	if got, _, _ := unstructured.NestedString(queue.Object, "spec", "clusterQueue"); got != "nexus-cq" {
		t.Errorf("the LocalQueue points to %q", got)
	}
	var policy networkingv1.NetworkPolicy
	mustDo(t, c.Get(context.Background(), key("proj-a", "nexus-egress"), &policy))
	var binding rbacv1.RoleBinding
	mustDo(t, c.Get(context.Background(), key("proj-a", "nexus-operator"), &binding))
	if len(binding.Subjects) != 1 || binding.Subjects[0].Name != "nexus-operator" || binding.Subjects[0].Namespace != "nexus-system" ||
		binding.RoleRef.Kind != "ClusterRole" || binding.RoleRef.Name != kube.ProjectRole {
		t.Errorf("got binding %+v", binding)
	}
}

func TestEnsureKeepsTheLabelsOfAnExistingNamespace(t *testing.T) {
	p, c := provisionerOn(interceptor.Funcs{}, namespace("proj-a", map[string]string{"team": "payments"}))

	mustDo(t, p.Ensure(context.Background(), "proj-a"))

	var ns corev1.Namespace
	mustDo(t, c.Get(context.Background(), key("", "proj-a"), &ns))
	if ns.Labels["team"] != "payments" || ns.Labels[kube.ProjectLabel] != "true" {
		t.Errorf("got labels %v", ns.Labels)
	}
}

func TestEnsureRestoresWhatSomeoneChangedAndCanRunAgain(t *testing.T) {
	p, c := provisionerOn(interceptor.Funcs{})
	mustDo(t, p.Ensure(context.Background(), "proj-a"))
	var policy networkingv1.NetworkPolicy
	mustDo(t, c.Get(context.Background(), key("proj-a", "nexus-egress"), &policy))
	policy.Spec.Ingress = []networkingv1.NetworkPolicyIngressRule{{}} // opens every ingress
	mustDo(t, c.Update(context.Background(), &policy))

	mustDo(t, p.Ensure(context.Background(), "proj-a"))
	mustDo(t, p.Ensure(context.Background(), "proj-a"))

	mustDo(t, c.Get(context.Background(), key("proj-a", "nexus-egress"), &policy))
	if len(policy.Spec.Ingress) != 0 {
		t.Errorf("the policy still opens ingress: %+v", policy.Spec.Ingress)
	}
}

func TestThePolicyAllowsEgressOnlyToDNSToTheControlPlaneToTheForgeAndToThePublicInternetOverHTTPS(t *testing.T) {
	p, c := provisionerOn(interceptor.Funcs{})
	mustDo(t, p.Ensure(context.Background(), "proj-a"))
	var policy networkingv1.NetworkPolicy
	mustDo(t, c.Get(context.Background(), key("proj-a", "nexus-egress"), &policy))

	types := policy.Spec.PolicyTypes
	if !reflect.DeepEqual(types, []networkingv1.PolicyType{networkingv1.PolicyTypeIngress, networkingv1.PolicyTypeEgress}) ||
		len(policy.Spec.Ingress) != 0 || len(policy.Spec.PodSelector.MatchLabels) != 0 {
		t.Errorf("got types %v, %d ingress rules, selector %v", types, len(policy.Spec.Ingress), policy.Spec.PodSelector)
	}
	if len(policy.Spec.Egress) != 4 {
		t.Fatalf("got %d egress rules, want DNS, control plane, forge, public internet", len(policy.Spec.Egress))
	}
	dns, plane, forge, public := policy.Spec.Egress[0], policy.Spec.Egress[1], policy.Spec.Egress[2], policy.Spec.Egress[3]
	if len(dns.Ports) != 2 || dns.Ports[0].Port.IntValue() != 53 || dns.To[0].NamespaceSelector.MatchLabels["kubernetes.io/metadata.name"] != "kube-system" {
		t.Errorf("got DNS rule %+v", dns)
	}
	if len(plane.Ports) != 1 || plane.Ports[0].Port.IntValue() != 7443 || plane.To[0].NamespaceSelector.MatchLabels["kubernetes.io/metadata.name"] != "nexus-system" {
		t.Errorf("got control plane rule %+v", plane)
	}
	// The clone and the push reach Forgejo by its Service, whose pod address is in a private range the public rule closes.
	if len(forge.Ports) != 1 || forge.Ports[0].Port.IntValue() != 3000 || len(forge.To) != 1 ||
		forge.To[0].NamespaceSelector.MatchLabels["kubernetes.io/metadata.name"] != "nexus-forge" ||
		forge.To[0].PodSelector == nil || forge.To[0].PodSelector.MatchLabels["app.kubernetes.io/name"] != "forgejo" {
		t.Errorf("got forge rule %+v", forge)
	}
	// The API of the model, like the registries of packages, answers on 443.
	block := public.To[0].IPBlock
	if block == nil || block.CIDR != "0.0.0.0/0" || !reflect.DeepEqual(block.Except, []string{"10.0.0.0/8", "172.16.0.0/12", "192.168.0.0/16", "169.254.0.0/16"}) ||
		len(public.Ports) != 1 || public.Ports[0].Port.IntValue() != 443 || *public.Ports[0].Protocol != corev1.ProtocolTCP {
		t.Errorf("got public rule %+v", public)
	}
}

// The rights of the operator in a project are those of the ClusterRole of the chart, bound in the namespace: the operator
// needs only bind on that one name, and creates no Role of its own.
func TestTheOperatorRoleIsLimitedToWhatTheOperatorDoesInTheNamespace(t *testing.T) {
	want := []rbacv1.PolicyRule{
		{APIGroups: []string{""}, Resources: []string{"secrets"}, Verbs: []string{"get", "create", "update", "delete"}},
		{APIGroups: []string{""}, Resources: []string{"configmaps"}, Verbs: []string{"get", "create", "update", "delete"}},
		{APIGroups: []string{"batch"}, Resources: []string{"jobs"}, Verbs: []string{"create", "delete"}},
		{APIGroups: []string{""}, Resources: []string{"persistentvolumeclaims"}, Verbs: []string{"create", "delete"}},
		{APIGroups: []string{""}, Resources: []string{"serviceaccounts"}, Verbs: []string{"create", "delete"}},
		{APIGroups: []string{"rbac.authorization.k8s.io"}, Resources: []string{"roles", "rolebindings"}, Verbs: []string{"create", "get", "update", "delete"}},
		{APIGroups: []string{""}, Resources: []string{"pods/exec"}, Verbs: []string{"create"}},
		{APIGroups: []string{"nexus.dashboard"}, Resources: []string{"workflowruns"}, Verbs: []string{"create"}},
	}
	if got := kube.OperatorRules(); !reflect.DeepEqual(got, want) {
		t.Errorf("got rules %+v", got)
	}
}

// Scenario « Reprise » on a project prepared before: its binding to the Role of the namespace is replaced by one to the
// ClusterRole (a roleRef cannot change), and the Role goes.
func TestARoleBindingOfAnOlderPreparationIsReplaced(t *testing.T) {
	old := &rbacv1.RoleBinding{ObjectMeta: metav1.ObjectMeta{Namespace: "proj-a", Name: "nexus-operator"},
		RoleRef: rbacv1.RoleRef{APIGroup: rbacv1.GroupName, Kind: "Role", Name: "nexus-operator"}}
	role := &rbacv1.Role{ObjectMeta: metav1.ObjectMeta{Namespace: "proj-a", Name: "nexus-operator"}}
	p, c := provisionerOn(interceptor.Funcs{}, old, role)
	mustDo(t, p.Ensure(context.Background(), "proj-a"))
	var binding rbacv1.RoleBinding
	mustDo(t, c.Get(context.Background(), key("proj-a", "nexus-operator"), &binding))
	if binding.RoleRef.Kind != "ClusterRole" || binding.RoleRef.Name != kube.ProjectRole {
		t.Errorf("roleRef = %+v, want the ClusterRole %s", binding.RoleRef, kube.ProjectRole)
	}
	if err := c.Get(context.Background(), key("proj-a", "nexus-operator"), &rbacv1.Role{}); err == nil {
		t.Error("the Role of the older preparation is still there")
	}
}

func TestAClusterThatCannotAnswerGivesAProvisionErrorWithItsCause(t *testing.T) {
	down := errors.New("connection refused")
	p, _ := provisionerOn(interceptor.Funcs{
		Get: func(context.Context, client.WithWatch, client.ObjectKey, client.Object, ...client.GetOption) error {
			return down
		},
	})

	err := p.Ensure(context.Background(), domain.ProjectID("proj-a"))

	var failed *kube.RepositoryError
	if !errors.As(err, &failed) || failed.Op != "ensure" || !errors.Is(err, down) {
		t.Errorf("got %v", err)
	}
}

func TestWithoutAForgeThePolicyOpensNoPathToIt(t *testing.T) {
	cfg := provisionConfig()
	cfg.Forge = kube.ForgeRef{}
	c := fake.NewClientBuilder().Build()
	mustDo(t, kube.NewProvisioner(c, cfg).Ensure(context.Background(), "proj-a"))
	var policy networkingv1.NetworkPolicy
	mustDo(t, c.Get(context.Background(), key("proj-a", "nexus-egress"), &policy))
	if len(policy.Spec.Egress) != 3 {
		t.Errorf("got %d egress rules, want DNS, control plane, public internet", len(policy.Spec.Egress))
	}
}
