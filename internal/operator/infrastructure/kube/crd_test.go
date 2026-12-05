package kube_test

import (
	"bytes"
	"encoding/json"
	"os"
	"reflect"
	"slices"
	"sort"
	"strings"
	"testing"

	"k8s.io/apiextensions-apiserver/pkg/apis/apiextensions"
	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	structuralschema "k8s.io/apiextensions-apiserver/pkg/apiserver/schema"
	"k8s.io/apiextensions-apiserver/pkg/apiserver/validation"
	"sigs.k8s.io/yaml"

	"github.com/gplanchat/susan/internal/operator/domain"
	"github.com/gplanchat/susan/internal/operator/infrastructure/kube"
)

const (
	crdPath     = "../../../../deploy/crds/workflowruns.nexus.dashboard.yaml"
	helmCRDPath = "../../../../deploy/helm/nexus-factory/crds/workflowruns.nexus.dashboard.yaml"
)

// The chart installs its own copy of the CRD: a field added to one file only would be dropped by the API server.
func TestTheHelmCRDMatchesTheDeployCRD(t *testing.T) {
	deploy, err := os.ReadFile(crdPath)
	mustDo(t, err)
	helm, err := os.ReadFile(helmCRDPath)
	mustDo(t, err)

	if !bytes.Equal(deploy, helm) {
		t.Errorf("%s and %s differ", crdPath, helmCRDPath)
	}
}

func loadCRD(t *testing.T) apiextensionsv1.CustomResourceDefinition {
	t.Helper()
	data, err := os.ReadFile(crdPath)
	mustDo(t, err)
	var crd apiextensionsv1.CustomResourceDefinition
	mustDo(t, yaml.UnmarshalStrict(data, &crd))
	return crd
}

func schemaOf(t *testing.T, crd apiextensionsv1.CustomResourceDefinition) *apiextensionsv1.JSONSchemaProps {
	t.Helper()
	if len(crd.Spec.Versions) != 1 || crd.Spec.Versions[0].Schema == nil {
		t.Fatalf("the CRD must hold one version with a schema, got %d versions", len(crd.Spec.Versions))
	}
	return crd.Spec.Versions[0].Schema.OpenAPIV3Schema
}

// violations are the messages the API server would answer for a resource, validated against the CRD schema.
func violations(t *testing.T, res kube.WorkflowRun) []string {
	t.Helper()
	var internal apiextensions.JSONSchemaProps
	mustDo(t, apiextensionsv1.Convert_v1_JSONSchemaProps_To_apiextensions_JSONSchemaProps(schemaOf(t, loadCRD(t)), &internal, nil))
	validator, _, err := validation.NewSchemaValidator(&internal)
	mustDo(t, err)
	data, err := json.Marshal(res)
	mustDo(t, err)
	var object map[string]any
	mustDo(t, json.Unmarshal(data, &object))

	var out []string
	for _, e := range validation.ValidateCustomResource(nil, object, validator) {
		out = append(out, e.Error())
	}
	return out
}

func TestTheCRDDeclaresTheWorkflowRunResourceWithAStatusSubresource(t *testing.T) {
	crd := loadCRD(t)

	if crd.Spec.Group != "nexus.dashboard" || crd.Spec.Names.Kind != kube.Kind || crd.Spec.Names.Plural != "workflowruns" ||
		crd.Spec.Scope != apiextensionsv1.NamespaceScoped || crd.Name != "workflowruns.nexus.dashboard" {
		t.Errorf("got %q group %q kind %q plural %q scope %q", crd.Name, crd.Spec.Group, crd.Spec.Names.Kind, crd.Spec.Names.Plural, crd.Spec.Scope)
	}
	if len(crd.Spec.Versions) != 1 {
		t.Fatalf("got %d versions, want 1", len(crd.Spec.Versions))
	}
	v := crd.Spec.Versions[0]
	if crd.Spec.Group+"/"+v.Name != kube.APIVersion || !v.Served || !v.Storage {
		t.Errorf("got version %q served %v stored %v", v.Name, v.Served, v.Storage)
	}
	if v.Subresources == nil || v.Subresources.Status == nil {
		t.Error("the version has no status subresource, which RunRepository.Save writes to")
	}
}

func TestTheSchemaAcceptsEveryResourceTheOperatorWrites(t *testing.T) {
	for name, run := range runsInEveryState(t) {
		t.Run(name, func(t *testing.T) {
			if got := violations(t, kube.ResourceFor(run)); len(got) != 0 {
				t.Errorf("got %v", got)
			}
		})
	}
}

func TestTheSchemaAcceptsASubmissionWithoutStatus(t *testing.T) {
	if got := violations(t, resource("w", "change", "branch")); len(got) != 0 {
		t.Errorf("got %v", got)
	}
}

func TestTheSchemaRefusesAResourceThatBreaksTheModel(t *testing.T) {
	longName := strings.Repeat("a", 254)
	cases := map[string]func(*kube.WorkflowRun){
		"an empty workflow":               func(r *kube.WorkflowRun) { r.Spec.Workflow = "" },
		"an input name with a slash":      func(r *kube.WorkflowRun) { r.Spec.InputNames = []string{"a/b"} },
		"an input name that is too long":  func(r *kube.WorkflowRun) { r.Spec.InputNames = []string{longName} },
		"an empty input name":             func(r *kube.WorkflowRun) { r.Spec.InputNames = []string{""} },
		"a state the model does not have": func(r *kube.WorkflowRun) { r.Status.State = "paused" },
	}
	for name, change := range cases {
		t.Run(name, func(t *testing.T) {
			res := resource("w", "change")
			change(&res)

			if got := violations(t, res); len(got) == 0 {
				t.Error("the schema accepts it")
			}
		})
	}
}

func TestTheSchemaListsTheStatesOfTheModel(t *testing.T) {
	state := schemaOf(t, loadCRD(t)).Properties["status"].Properties["state"]
	var got []string
	for _, raw := range state.Enum {
		var s string
		mustDo(t, json.Unmarshal(raw.Raw, &s))
		got = append(got, s)
	}
	var want []string
	for _, s := range domain.States() {
		want = append(want, string(s))
	}
	sort.Strings(got)
	sort.Strings(want)
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
}

// jsonFields are the JSON names of the fields of a struct.
func jsonFields(v any) []string {
	var names []string
	typ := reflect.TypeOf(v)
	for i := range typ.NumField() {
		if name, _, _ := strings.Cut(typ.Field(i).Tag.Get("json"), ","); name != "" && name != "-" {
			names = append(names, name)
		}
	}
	sort.Strings(names)
	return names
}

func propertyNames(p apiextensionsv1.JSONSchemaProps) []string {
	var names []string
	for name := range p.Properties {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

func TestTheSchemaDescribesTheFieldsOfTheSpecAndOfTheStatusAndNoOther(t *testing.T) {
	schema := schemaOf(t, loadCRD(t))

	for name, c := range map[string]struct {
		got  []string
		want []string
	}{
		"spec":   {propertyNames(schema.Properties["spec"]), jsonFields(kube.Spec{})},
		"status": {propertyNames(schema.Properties["status"]), jsonFields(kube.Status{})},
	} {
		if !reflect.DeepEqual(c.got, c.want) {
			t.Errorf("%s: the schema has %v, the Go type has %v", name, c.got, c.want)
		}
	}
}

// The API server refuses to install a CRD whose schema is not structural: every property needs a type.
func TestTheSchemaIsStructural(t *testing.T) {
	var internal apiextensions.JSONSchemaProps
	mustDo(t, apiextensionsv1.Convert_v1_JSONSchemaProps_To_apiextensions_JSONSchemaProps(schemaOf(t, loadCRD(t)), &internal, nil))
	structural, err := structuralschema.NewStructural(&internal)
	mustDo(t, err)

	if errs := structuralschema.ValidateStructural(nil, structural); len(errs) != 0 {
		t.Errorf("got %v", errs)
	}
}

// The operator writes the status only: Find reads the spec back, while the Secret and the Job were made from the
// spec at admission. A transition rule keeps the spec from changing after the creation.
func TestTheSpecCannotChangeAfterTheCreation(t *testing.T) {
	spec := schemaOf(t, loadCRD(t)).Properties["spec"]

	var rules []string
	for _, v := range spec.XValidations {
		rules = append(rules, v.Rule)
	}
	if !slices.Contains(rules, "self == oldSelf") {
		t.Errorf("the spec has the rules %q, want a transition rule \"self == oldSelf\"", rules)
	}
}
