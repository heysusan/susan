package kube

import (
	"context"
	"strings"

	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/util/intstr"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"

	"github.com/gplanchat/susan/internal/operator/domain"
)

var (
	localQueueGVK  = schema.GroupVersionKind{Group: "kueue.x-k8s.io", Version: "v1beta2", Kind: "LocalQueue"}
	certificateGVK = schema.GroupVersionKind{Group: "cert-manager.io", Version: "v1", Kind: "Certificate"}
)

// CollectorCertificate is the Certificate, and its Secret, that nexus-collector presents to the operator.
const CollectorCertificate = "nexus-collector-tls"

// UnknownStepError means a step of the preparation is not one of the cluster.
type UnknownStepError struct{ Step domain.ProjectStep }

func (*UnknownStepError) Error() string {
	return "This step of the preparation is not done in the cluster."
}

type ServiceAccountRef struct{ Namespace, Name string }

type ControlPlaneRef struct {
	Namespace string
	Port      int32
}

// ForgeRef is the Forgejo the runs clone from and push to, reached by its Service: the pods labelled
// app.kubernetes.io/name=forgejo in Namespace, on the HTTP Port of the container. An empty Namespace opens no path to it.
type ForgeRef struct {
	Namespace string
	Port      int32
}

// ProvisionConfig describes what each project namespace gets. QueueName is the LocalQueue the Jobs name; ClusterQueue
// is the one that holds the global ceiling.
type ProvisionConfig struct {
	QueueName    string
	ClusterQueue string
	Operator     ServiceAccountRef
	ControlPlane ControlPlaneRef
	Forge        ForgeRef
	// Issuer is the ClusterIssuer of the client certificate of the agents; empty: the certificate step does nothing.
	Issuer string
}

// Provisioner prepares the namespace of a project: its label, its queue, an egress-only network policy and the rights
// the operator needs in it, which stop at that namespace. Ensure creates what is missing and restores what someone
// changed, so that it can run again.
type Provisioner struct {
	c   client.Client
	cfg ProvisionConfig
}

func NewProvisioner(c client.Client, cfg ProvisionConfig) *Provisioner {
	return &Provisioner{c: c, cfg: cfg}
}

// clusterSteps are the steps of a preparation that live in the cluster, in order.
var clusterSteps = []domain.ProjectStep{domain.StepNamespace, domain.StepQueue, domain.StepPolicy, domain.StepRole, domain.StepCertificate}

// Ensure does every step of the cluster for a project, in order.
func (p *Provisioner) Ensure(ctx context.Context, project domain.ProjectID) error {
	for _, step := range clusterSteps {
		if err := p.Step(ctx, project, step); err != nil {
			return err
		}
	}
	return nil
}

// Step does one step of the cluster: it creates what is missing and restores what someone changed. The certificate step
// does nothing without an Issuer. A step that is not of the cluster is an error.
func (p *Provisioner) Step(ctx context.Context, project domain.ProjectID, step domain.ProjectStep) error {
	ns := string(project)
	var obj client.Object
	var mutate func() error
	switch step {
	case domain.StepNamespace:
		namespace := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: ns}}
		labels, annotations, err := p.projectMetadata(ctx, project)
		if err != nil {
			return err
		}
		obj, mutate = namespace, func() error {
			if namespace.Labels == nil {
				namespace.Labels = map[string]string{}
			}
			namespace.Labels[ProjectLabel] = "true"
			for k, v := range labels {
				namespace.Labels[k] = v
			}
			if len(annotations) > 0 && namespace.Annotations == nil {
				namespace.Annotations = map[string]string{}
			}
			for k, v := range annotations {
				namespace.Annotations[k] = v
			}
			return nil
		}
	case domain.StepQueue:
		queue := &unstructured.Unstructured{}
		queue.SetGroupVersionKind(localQueueGVK)
		queue.SetNamespace(ns)
		queue.SetName(p.cfg.QueueName)
		obj, mutate = queue, func() error {
			return unstructured.SetNestedField(queue.Object, p.cfg.ClusterQueue, "spec", "clusterQueue")
		}
	case domain.StepPolicy:
		api, err := p.apiServerEgress(ctx)
		if err != nil {
			return err
		}
		policy := &networkingv1.NetworkPolicy{ObjectMeta: metav1.ObjectMeta{Namespace: ns, Name: "nexus-egress"}}
		obj, mutate = policy, func() error {
			policy.Spec = p.egressOnly()
			policy.Spec.Egress = append(policy.Spec.Egress, api...)
			return nil
		}
	case domain.StepRole:
		if err := p.replaceOlderBinding(ctx, ns); err != nil {
			return err
		}
		binding := &rbacv1.RoleBinding{ObjectMeta: metav1.ObjectMeta{Namespace: ns, Name: "nexus-operator"}}
		obj, mutate = binding, func() error {
			if binding.RoleRef.Name == "" { // a RoleRef cannot change: it is set at the creation
				binding.RoleRef = rbacv1.RoleRef{APIGroup: rbacv1.GroupName, Kind: "ClusterRole", Name: ProjectRole}
			}
			binding.Subjects = []rbacv1.Subject{{Kind: rbacv1.ServiceAccountKind, Namespace: p.cfg.Operator.Namespace, Name: p.cfg.Operator.Name}}
			return nil
		}
	case domain.StepCertificate:
		if p.cfg.Issuer == "" {
			return nil
		}
		cert := &unstructured.Unstructured{}
		cert.SetGroupVersionKind(certificateGVK)
		cert.SetNamespace(ns)
		cert.SetName(CollectorCertificate)
		obj, mutate = cert, func() error { return p.certificateSpec(cert, project) }
	default:
		return &UnknownStepError{Step: step}
	}
	if _, err := controllerutil.CreateOrUpdate(ctx, p.c, obj, mutate); err != nil {
		return wrap("ensure", err)
	}
	return nil
}

// replaceOlderBinding removes the binding of a preparation that bound the Role of the namespace, and that Role: a roleRef
// cannot change, the binding to ProjectRole replaces it.
func (p *Provisioner) replaceOlderBinding(ctx context.Context, ns string) error {
	var binding rbacv1.RoleBinding
	err := p.c.Get(ctx, client.ObjectKey{Namespace: ns, Name: "nexus-operator"}, &binding)
	if apierrors.IsNotFound(err) || (err == nil && binding.RoleRef.Kind == "ClusterRole" && binding.RoleRef.Name == ProjectRole) {
		return nil
	}
	if err != nil {
		return wrap("ensure", err)
	}
	// The Role first: the older binding still gives the operator the right to delete it.
	role := &rbacv1.Role{ObjectMeta: metav1.ObjectMeta{Namespace: ns, Name: "nexus-operator"}}
	if err := p.c.Delete(ctx, role); err != nil && !apierrors.IsNotFound(err) {
		return wrap("ensure", err)
	}
	if err := p.c.Delete(ctx, &binding); err != nil && !apierrors.IsNotFound(err) {
		return wrap("ensure", err)
	}
	return nil
}

// apiServerEgress opens the API server of the cluster to the pods of a project: nexus-exec relays the commands of a run to
// the containers of its services through pods/exec. The addresses come from the Endpoints of the Service kubernetes, each
// alone and on its port only; the network policy sees them after the translation of the Service address. A cluster
// without these Endpoints opens nothing. The addresses are read again at each preparation: after a node joins or leaves,
// prepare the projects again.
func (p *Provisioner) apiServerEgress(ctx context.Context) ([]networkingv1.NetworkPolicyEgressRule, error) {
	var endpoints corev1.Endpoints //nolint:staticcheck // the Endpoints of the Service kubernetes: one object, read by name
	err := p.c.Get(ctx, client.ObjectKey{Namespace: "default", Name: "kubernetes"}, &endpoints)
	if apierrors.IsNotFound(err) {
		return nil, nil
	}
	if err != nil {
		return nil, wrap("api server", err)
	}
	tcp := corev1.ProtocolTCP
	var rules []networkingv1.NetworkPolicyEgressRule
	for _, subset := range endpoints.Subsets {
		var ports []networkingv1.NetworkPolicyPort
		for _, port := range subset.Ports {
			number := intstr.FromInt32(port.Port)
			ports = append(ports, networkingv1.NetworkPolicyPort{Protocol: &tcp, Port: &number})
		}
		for _, address := range subset.Addresses {
			rules = append(rules, networkingv1.NetworkPolicyEgressRule{
				To:    []networkingv1.NetworkPolicyPeer{{IPBlock: &networkingv1.IPBlock{CIDR: hostCIDR(address.IP)}}},
				Ports: ports,
			})
		}
	}
	return rules, nil
}

// hostCIDR is the block of one address: /32 for IPv4, /128 for IPv6.
func hostCIDR(ip string) string {
	if strings.Contains(ip, ":") {
		return ip + "/128"
	}
	return ip + "/32"
}

// certificateSpec is the client certificate that nexus-collector presents to the operator, issued by the authority of the
// cluster: a year, renewed a month before its end.
func (p *Provisioner) certificateSpec(cert *unstructured.Unstructured, project domain.ProjectID) error {
	return unstructured.SetNestedField(cert.Object, map[string]any{
		"secretName":  CollectorCertificate,
		"commonName":  "agent-" + string(project),
		"duration":    "8760h",
		"renewBefore": "720h",
		"usages":      []any{"client auth", "digital signature"},
		"privateKey":  map[string]any{"algorithm": "ECDSA", "size": int64(256)},
		"issuerRef":   map[string]any{"name": p.cfg.Issuer, "kind": "ClusterIssuer"},
	}, "spec")
}

// egressOnly denies all ingress and allows egress to the DNS, to the control plane, to the forge and to the public
// internet on 443, where the model providers and the registries of packages are. The private ranges stay closed: a run
// cannot reach the cluster's other workloads. Native policies know no host names: the nodes' firewall narrows the
// public internet further.
func (p *Provisioner) egressOnly() networkingv1.NetworkPolicySpec {
	udp, tcp := corev1.ProtocolUDP, corev1.ProtocolTCP
	dns, plane := intstr.FromInt32(53), intstr.FromInt32(p.cfg.ControlPlane.Port)
	inNamespace := func(name string) []networkingv1.NetworkPolicyPeer {
		return []networkingv1.NetworkPolicyPeer{{NamespaceSelector: &metav1.LabelSelector{
			MatchLabels: map[string]string{"kubernetes.io/metadata.name": name},
		}}}
	}
	https := intstr.FromInt32(443)
	egress := []networkingv1.NetworkPolicyEgressRule{
		{To: inNamespace("kube-system"), Ports: []networkingv1.NetworkPolicyPort{{Protocol: &udp, Port: &dns}, {Protocol: &tcp, Port: &dns}}},
		{To: inNamespace(p.cfg.ControlPlane.Namespace), Ports: []networkingv1.NetworkPolicyPort{{Protocol: &tcp, Port: &plane}}},
	}
	if f := p.cfg.Forge; f.Namespace != "" {
		port := intstr.FromInt32(f.Port)
		forge := inNamespace(f.Namespace)
		forge[0].PodSelector = &metav1.LabelSelector{MatchLabels: map[string]string{"app.kubernetes.io/name": "forgejo"}}
		egress = append(egress, networkingv1.NetworkPolicyEgressRule{To: forge, Ports: []networkingv1.NetworkPolicyPort{{Protocol: &tcp, Port: &port}}})
	}
	egress = append(egress, networkingv1.NetworkPolicyEgressRule{
		To: []networkingv1.NetworkPolicyPeer{{IPBlock: &networkingv1.IPBlock{
			CIDR: "0.0.0.0/0", Except: []string{"10.0.0.0/8", "172.16.0.0/12", "192.168.0.0/16", "169.254.0.0/16"},
		}}},
		Ports: []networkingv1.NetworkPolicyPort{{Protocol: &tcp, Port: &https}},
	})
	return networkingv1.NetworkPolicySpec{
		PodSelector: metav1.LabelSelector{},
		PolicyTypes: []networkingv1.PolicyType{networkingv1.PolicyTypeIngress, networkingv1.PolicyTypeEgress},
		Egress:      egress,
	}
}

// ProjectRole is the ClusterRole of the chart that holds the rights of the operator in a project, bound in each project
// namespace. Its rules are OperatorRules.
const ProjectRole = "nexus-operator-project"

// OperatorRules are the rights of the operator in the namespace of a project, through ProjectRole. The chart renders them.
func OperatorRules() []rbacv1.PolicyRule {
	return []rbacv1.PolicyRule{
		{APIGroups: []string{""}, Resources: []string{"secrets"}, Verbs: []string{"get", "create", "update", "delete"}},
		{APIGroups: []string{""}, Resources: []string{"configmaps"}, Verbs: []string{"get", "create", "update", "delete"}},
		{APIGroups: []string{"batch"}, Resources: []string{"jobs"}, Verbs: []string{"create", "delete"}},
		{APIGroups: []string{""}, Resources: []string{"persistentvolumeclaims"}, Verbs: []string{"create", "delete"}}, // the journal volume of each run
		// The account of a run with services, limited to the pod of the run. The operator may only give a right it holds
		// itself, hence pods/exec: it never calls it.
		{APIGroups: []string{""}, Resources: []string{"serviceaccounts"}, Verbs: []string{"create", "delete"}},
		{APIGroups: []string{"rbac.authorization.k8s.io"}, Resources: []string{"roles", "rolebindings"}, Verbs: []string{"create", "get", "update", "delete"}},
		{APIGroups: []string{""}, Resources: []string{"pods/exec"}, Verbs: []string{"create"}},
		// The WorkflowRun of a run requested through the API; its status goes through the ClusterRole of the operator.
		{APIGroups: []string{"nexus.dashboard"}, Resources: []string{"workflowruns"}, Verbs: []string{"create"}},
	}
}

// projectMetadata are the owner label and the repository annotation of the namespace of a project, read from its Project
// resource; none without one.
func (p *Provisioner) projectMetadata(ctx context.Context, project domain.ProjectID) (map[string]string, map[string]string, error) {
	obj := &unstructured.Unstructured{}
	obj.SetGroupVersionKind(projectGVK)
	err := p.c.Get(ctx, client.ObjectKey{Name: string(project)}, obj)
	if apierrors.IsNotFound(err) {
		return nil, nil, nil
	}
	if err != nil {
		return nil, nil, wrap("ensure", err)
	}
	repository, _, _ := unstructured.NestedString(obj.Object, "spec", "repository")
	labels, annotations := repositoryMetadata(repository)
	return labels, annotations, nil
}
