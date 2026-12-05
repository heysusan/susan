package kube

import (
	"context"
	"strings"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/gplanchat/susan/internal/operator/domain"
)

var projectGVK = gvk.GroupVersion().WithKind("Project")

const (
	// OwnerLabel holds the owner of the repository of a project, on its Project resource and its namespace, cut to the
	// rules of a label value: the id of a project says nothing of its repository.
	OwnerLabel = "susan.dev/owner"
	// RepositoryAnnotation holds the full name of the repository of a project, owner/name, on its Project resource and its
	// namespace.
	RepositoryAnnotation = "susan.dev/repository"
)

// OwnerLabelValue cuts an owner to the rules of a label value: lowercase, the characters a label value accepts, 63 at most,
// a letter or a digit first and last.
func OwnerLabelValue(owner string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(owner) {
		if r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '-' || r == '_' || r == '.' {
			b.WriteRune(r)
		}
	}
	out := b.String()
	if len(out) > 63 {
		out = out[:63]
	}
	return strings.Trim(out, "-_.")
}

// repositoryMetadata are the label and the annotation that name the repository of a project; none for a repository the
// registry would refuse.
func repositoryMetadata(repository string) (labels, annotations map[string]string) {
	path := repository
	if _, rest, external := strings.Cut(repository, ":"); external {
		path = rest
	}
	owner, _, ok := strings.Cut(path, "/")
	if !ok {
		return nil, nil
	}
	labels = map[string]string{}
	if value := OwnerLabelValue(owner); value != "" {
		labels[OwnerLabel] = value
	}
	return labels, map[string]string{RepositoryAnnotation: repository}
}

// ProjectCluster is the cluster side of the preparation of a project: the namespace, the steps of the Provisioner and the
// credentials Secret, with the source of its credential of the model. It reads from the API server, not from a cache.
type ProjectCluster struct {
	*Provisioner
	*SecretCredentials
	*ProjectModels
	c client.Client
}

func NewProjectCluster(c client.Client, cfg ProvisionConfig) *ProjectCluster {
	return &ProjectCluster{Provisioner: NewProvisioner(c, cfg), SecretCredentials: NewSecretCredentials(c), ProjectModels: NewProjectModels(c, c), c: c}
}

// Namespace tells whether the namespace of a project exists and whether it is marked as a project.
func (pc *ProjectCluster) Namespace(ctx context.Context, project domain.ProjectID) (bool, bool, error) {
	var ns corev1.Namespace
	err := pc.c.Get(ctx, client.ObjectKey{Name: string(project)}, &ns)
	if apierrors.IsNotFound(err) {
		return false, false, nil
	}
	if err != nil {
		return false, false, wrap("namespace", err)
	}
	return true, ns.Labels[ProjectLabel] == "true", nil
}

// Ensure does one step of the cluster.
func (pc *ProjectCluster) Ensure(ctx context.Context, project domain.ProjectID, step domain.ProjectStep) error {
	return pc.Step(ctx, project, step)
}

// Repository reads the repository recorded in the Project resource of a project; found is false without resource.
func (pc *ProjectCluster) Repository(ctx context.Context, project domain.ProjectID) (string, bool, error) {
	obj := &unstructured.Unstructured{}
	obj.SetGroupVersionKind(projectGVK)
	err := pc.c.Get(ctx, client.ObjectKey{Name: string(project)}, obj)
	if apierrors.IsNotFound(err) {
		return "", false, nil
	}
	if err != nil {
		return "", false, wrap("project", err)
	}
	repository, _, _ := unstructured.NestedString(obj.Object, "spec", "repository")
	return repository, true, nil
}

// RecordRepository creates the Project resource of a project with its repository and returns the recorded one. When
// the resource already exists, it returns the repository the resource holds.
func (pc *ProjectCluster) RecordRepository(ctx context.Context, project domain.ProjectID, repository string) (string, error) {
	obj := &unstructured.Unstructured{}
	obj.SetGroupVersionKind(projectGVK)
	obj.SetName(string(project))
	labels, annotations := repositoryMetadata(repository)
	obj.SetLabels(labels)
	obj.SetAnnotations(annotations)
	obj.Object["spec"] = map[string]any{"repository": repository}
	err := pc.c.Create(ctx, obj)
	if apierrors.IsAlreadyExists(err) {
		recorded, _, err := pc.Repository(ctx, project)
		return recorded, err
	}
	if err != nil {
		return "", wrap("project", err)
	}
	return repository, nil
}

// FindByRepository finds the Project resource that records the repository, compared without regard to case as Forgejo
// does. It lists from the API server: a cache could miss a project recorded a moment ago.
func (pc *ProjectCluster) FindByRepository(ctx context.Context, repository string) (domain.ProjectID, bool, error) {
	list := &unstructured.UnstructuredList{}
	list.SetGroupVersionKind(projectGVK.GroupVersion().WithKind("ProjectList"))
	if err := pc.c.List(ctx, list); err != nil {
		return "", false, wrap("project", err)
	}
	for _, item := range list.Items {
		recorded, _, _ := unstructured.NestedString(item.Object, "spec", "repository")
		if strings.EqualFold(recorded, repository) {
			return domain.ProjectID(item.GetName()), true, nil
		}
	}
	return "", false, nil
}
