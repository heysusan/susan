package kube_test

import (
	"encoding/json"
	"os"
	"regexp"
	"testing"

	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	"sigs.k8s.io/yaml"
)

const (
	projectCRDPath      = "../../../../deploy/helm/nexus-factory/crds/projects.nexus.dashboard.yaml"
	repositoryFormsPath = "../../../../../nexus/cmd/nexusctl/testdata/repository-forms.json"
)

func loadProjectCRD(t *testing.T) apiextensionsv1.CustomResourceDefinition {
	t.Helper()
	data, err := os.ReadFile(projectCRDPath)
	if err != nil {
		t.Fatalf("the Project CRD must exist at %s: %v", projectCRDPath, err)
	}
	var crd apiextensionsv1.CustomResourceDefinition
	mustDo(t, yaml.UnmarshalStrict(data, &crd))
	return crd
}

func projectSpecSchema(t *testing.T, crd apiextensionsv1.CustomResourceDefinition) apiextensionsv1.JSONSchemaProps {
	t.Helper()
	if len(crd.Spec.Versions) != 1 || crd.Spec.Versions[0].Schema == nil || crd.Spec.Versions[0].Schema.OpenAPIV3Schema == nil {
		t.Fatalf("the Project CRD must hold one version with a schema, got %d versions", len(crd.Spec.Versions))
	}
	spec, ok := crd.Spec.Versions[0].Schema.OpenAPIV3Schema.Properties["spec"]
	if !ok {
		t.Fatal("the Project CRD schema must declare a spec property")
	}
	return spec
}

func TestTheProjectCRDIsClusterScopedWithARequiredRepository(t *testing.T) {
	crd := loadProjectCRD(t)

	if crd.Name != "projects.nexus.dashboard" {
		t.Errorf("name = %q, want projects.nexus.dashboard", crd.Name)
	}
	if crd.Spec.Group != "nexus.dashboard" {
		t.Errorf("group = %q, want nexus.dashboard", crd.Spec.Group)
	}
	if crd.Spec.Scope != apiextensionsv1.ClusterScoped {
		t.Errorf("scope = %q, want Cluster", crd.Spec.Scope)
	}
	names := crd.Spec.Names
	if names.Kind != "Project" || names.ListKind != "ProjectList" || names.Plural != "projects" || names.Singular != "project" {
		t.Errorf("names = %+v, want Project, ProjectList, projects, project", names)
	}
	if len(crd.Spec.Versions) != 1 {
		t.Fatalf("versions = %d, want 1", len(crd.Spec.Versions))
	}
	v := crd.Spec.Versions[0]
	if v.Name != "v1alpha1" || !v.Served || !v.Storage {
		t.Errorf("version = %s served=%t storage=%t, want v1alpha1 served and stored", v.Name, v.Served, v.Storage)
	}
	if v.Subresources != nil {
		t.Errorf("subresources = %+v, want none", v.Subresources)
	}

	root := v.Schema.OpenAPIV3Schema
	if len(root.Required) != 1 || root.Required[0] != "spec" {
		t.Errorf("required at the root = %v, want [spec]", root.Required)
	}
	if _, ok := root.Properties["status"]; ok {
		t.Error("the schema must not declare a status property")
	}
	spec := projectSpecSchema(t, crd)
	if len(spec.Required) != 1 || spec.Required[0] != "repository" {
		t.Errorf("required in spec = %v, want [repository]", spec.Required)
	}
	if repo, ok := spec.Properties["repository"]; !ok || repo.Type != "string" {
		t.Errorf("spec.repository = %+v, want a string property", repo)
	}
}

func TestTheProjectCRDPatternMatchesTheSharedForms(t *testing.T) {
	pattern := projectSpecSchema(t, loadProjectCRD(t)).Properties["repository"].Pattern
	re, err := regexp.Compile(pattern)
	if err != nil {
		t.Fatalf("the pattern %q of spec.repository does not compile: %v", pattern, err)
	}

	data, err := os.ReadFile(repositoryFormsPath)
	mustDo(t, err)
	var forms []struct {
		Input string `json:"input"`
		Valid bool   `json:"valid"`
	}
	mustDo(t, json.Unmarshal(data, &forms))
	if len(forms) == 0 {
		t.Fatal("the shared repository forms are empty")
	}

	for _, f := range forms {
		t.Run(f.Input, func(t *testing.T) {
			if got := re.MatchString(f.Input); got != f.Valid {
				t.Errorf("pattern %q matches %q = %t, want %t", pattern, f.Input, got, f.Valid)
			}
		})
	}
}
