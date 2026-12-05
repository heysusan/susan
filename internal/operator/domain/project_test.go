package domain_test

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"testing"

	"github.com/gplanchat/susan/internal/operator/domain"
)

// Scenario « Nom valide » and the names the namespace of a project cannot take.
func TestAProjectNameIsAValidNamespaceName(t *testing.T) {
	for _, name := range []string{"park", "a", "park-2", "0park"} {
		if _, err := domain.NewProjectName(name); err != nil {
			t.Errorf("NewProjectName(%q) = %v, want no error", name, err)
		}
	}
	for _, name := range []string{"", "Park", "-park", "park-", "par_k", "par.k", string(make([]byte, 64))} {
		_, err := domain.NewProjectName(name)
		var invalid *domain.InvalidProjectNameError
		if !errors.As(err, &invalid) {
			t.Errorf("NewProjectName(%q) = %v, want *InvalidProjectNameError", name, err)
		}
	}
}

// Scenario « Nom réservé »: the namespaces of Kubernetes and of the platform, existing or not, are no project names.
func TestAProjectNameIsNotAReservedNamespace(t *testing.T) {
	for _, name := range []string{"default", "kube-system", "kube-public", "kube-node-lease", "observability",
		"cert-manager", "kueue-system", "container-registry", "nexus-system", "nexus-forge", "microk8s-hostpath"} {
		_, err := domain.NewProjectName(name)
		var reserved *domain.ReservedProjectNameError
		if !errors.As(err, &reserved) {
			t.Errorf("NewProjectName(%q) = %v, want *ReservedProjectNameError", name, err)
		}
	}
	for _, name := range []string{"kube", "nexus", "my-default", "observability2"} {
		if _, err := domain.NewProjectName(name); err != nil {
			t.Errorf("NewProjectName(%q) = %v, want no error", name, err)
		}
	}
}

// Every namespace that deploy/ names in its manifests is reserved: adding a namespace of the platform without adding it
// to the reserved names fails here.
func TestTheNamespacesOfTheDeploymentAreReserved(t *testing.T) {
	literal := regexp.MustCompile(`(?m)^\s*namespace:\s*([a-z0-9-]+)\s*(#.*)?$`)
	seen := 0
	err := filepath.WalkDir("../../../deploy", func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || (filepath.Ext(path) != ".yaml" && filepath.Ext(path) != ".yml") {
			return err
		}
		content, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		for _, m := range literal.FindAllSubmatch(content, -1) {
			seen++
			var reserved *domain.ReservedProjectNameError
			if _, err := domain.NewProjectName(string(m[1])); !errors.As(err, &reserved) {
				t.Errorf("%s names the namespace %q, which a project can take: add it to the reserved names", path, m[1])
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if seen == 0 {
		t.Fatal("no namespace found under deploy/: the path or the pattern no longer matches")
	}
}

func states(p *domain.Preparation) []domain.PreparationStep {
	return p.Steps()
}

// Scenario « Premier projet »: the steps come in the order of the specification, all pending.
func TestAPreparationListsItsStepsInOrder(t *testing.T) {
	p := domain.NewPreparation("park")
	var names []domain.ProjectStep
	for _, s := range states(p) {
		names = append(names, s.Step)
		if s.Status != domain.ProjectStepPending {
			t.Errorf("step %s starts %s, want pending", s.Step, s.Status)
		}
	}
	want := []domain.ProjectStep{domain.StepNamespace, domain.StepQueue, domain.StepPolicy, domain.StepRole,
		domain.StepCertificate, domain.StepForgeAccount, domain.StepCredentials}
	if !reflect.DeepEqual(names, want) {
		t.Fatalf("steps = %v, want %v", names, want)
	}
}

// Scenario « Étape en échec »: a failed step keeps its cause, the next ones stay pending, and the project is not ready.
func TestAFailedStepStopsThePreparation(t *testing.T) {
	p := domain.NewPreparation("park")
	p.Done(domain.StepNamespace)
	p.Fail(domain.StepQueue, "the cluster queue is missing")
	if p.Ready() {
		t.Fatal("a preparation with a failed step is ready")
	}
	if next, ok := p.Next(); ok {
		t.Fatalf("Next() = %s, want none after a failure", next)
	}
	got := states(p)
	if got[1].Status != domain.ProjectStepFailed || got[1].Cause != "the cluster queue is missing" {
		t.Errorf("queue = %+v, want failed with its cause", got[1])
	}
	if got[2].Status != domain.ProjectStepPending {
		t.Errorf("policy = %+v, want pending", got[2])
	}
}

// Scenario « Reprise après échec »: a new attempt starts at the failed step, without doing the done ones again.
func TestAResumedPreparationStartsAtTheFailedStep(t *testing.T) {
	p := domain.NewPreparation("park")
	for _, s := range []domain.ProjectStep{domain.StepNamespace, domain.StepQueue, domain.StepPolicy, domain.StepRole} {
		p.Done(s)
	}
	p.Fail(domain.StepCertificate, "the issuer is not ready")
	p.Resume()
	if next, ok := p.Next(); !ok || next != domain.StepCertificate {
		t.Fatalf("Next() after Resume = %s, %v, want certificate", next, ok)
	}
	for _, s := range states(p)[:4] {
		if s.Status != domain.ProjectStepDone {
			t.Errorf("step %s = %s after Resume, want done", s.Step, s.Status)
		}
	}
	for _, s := range states(p)[4:] {
		p.Done(s.Step)
	}
	if !p.Ready() {
		t.Error("a preparation with every step done is not ready")
	}
}
