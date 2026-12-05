package domain

import (
	"regexp"
	"strings"
)

// projectName is a DNS label: the name of a project is the name of its namespace.
var projectName = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)

// InvalidProjectNameError means a name cannot be the name of a project: lowercase letters, digits and dashes, 63
// characters at most, no dash first or last.
type InvalidProjectNameError struct{ Name string }

func (*InvalidProjectNameError) Error() string {
	return "A project name is made of lowercase letters, digits and dashes, without a dash first or last."
}

// reservedNamespaces are the namespaces of Kubernetes and of the platform: a project never takes one, even before it
// exists on the cluster (observability is installed after the first projects, for instance).
// ponytail: fixed list; TestTheNamespacesOfTheDeploymentAreReserved fails when deploy/ names a namespace missing here.
var reservedNamespaces = map[string]bool{
	"default": true, "observability": true, "cert-manager": true, "kueue-system": true, "container-registry": true,
	"ingress": true, "metallb-system": true,
}

// reservedPrefixes are the prefixes of the namespaces of Kubernetes (kube-system, kube-public, kube-node-lease), of
// MicroK8s and of nexus (nexus-system, nexus-forge).
var reservedPrefixes = []string{"kube-", "microk8s-", "nexus-"}

// ReservedProjectNameError means a name is the name, or has the prefix, of a namespace of Kubernetes or of the platform.
type ReservedProjectNameError struct{ Name string }

func (*ReservedProjectNameError) Error() string {
	return "A project name cannot be the name of a namespace of Kubernetes or of the platform."
}

// NewProjectName checks a project name.
func NewProjectName(name string) (ProjectID, error) {
	if !projectName.MatchString(name) {
		return "", &InvalidProjectNameError{Name: name}
	}
	if reservedNamespaces[name] {
		return "", &ReservedProjectNameError{Name: name}
	}
	for _, prefix := range reservedPrefixes {
		if strings.HasPrefix(name, prefix) {
			return "", &ReservedProjectNameError{Name: name}
		}
	}
	return ProjectID(name), nil
}

// ProjectStep is one step of the preparation of a project. Each one is idempotent: doing it again completes what is
// missing and restores what was changed.
type ProjectStep string

const (
	StepNamespace    ProjectStep = "namespace"     // the namespace, marked as a project
	StepQueue        ProjectStep = "queue"         // the Kueue LocalQueue of the project
	StepPolicy       ProjectStep = "policy"        // the network policy of the pods of the runs
	StepRole         ProjectStep = "role"          // the Role of the operator in the namespace, and its binding
	StepCertificate  ProjectStep = "certificate"   // the client certificate of the agents
	StepForgeAccount ProjectStep = "forge-account" // the service account of the forge, collaborator of the repository
	StepCredentials  ProjectStep = "credentials"   // the Secret nexus-agent-credentials
)

// projectSteps is the order of the preparation.
var projectSteps = []ProjectStep{StepNamespace, StepQueue, StepPolicy, StepRole, StepCertificate, StepForgeAccount, StepCredentials}

// ProjectStepStatus is the state of a step of a preparation.
type ProjectStepStatus string

const (
	ProjectStepPending ProjectStepStatus = "pending"
	ProjectStepDone    ProjectStepStatus = "done"
	ProjectStepFailed  ProjectStepStatus = "failed"
)

// PreparationStep is a step with its state. Cause says why a failed step failed; it never holds a secret.
type PreparationStep struct {
	Step   ProjectStep
	Status ProjectStepStatus
	Cause  string
}

// Preparation is the preparation of a project: its steps, in order, each with its state.
type Preparation struct {
	project ProjectID
	steps   []PreparationStep
}

// NewPreparation starts the preparation of a project, every step pending.
func NewPreparation(project ProjectID) *Preparation {
	p := &Preparation{project: project}
	for _, s := range projectSteps {
		p.steps = append(p.steps, PreparationStep{Step: s, Status: ProjectStepPending})
	}
	return p
}

func (p *Preparation) Project() ProjectID { return p.project }

// Steps returns a copy of the steps.
func (p *Preparation) Steps() []PreparationStep { return append([]PreparationStep(nil), p.steps...) }

func (p *Preparation) set(step ProjectStep, status ProjectStepStatus, cause string) {
	for i := range p.steps {
		if p.steps[i].Step == step {
			p.steps[i].Status, p.steps[i].Cause = status, cause
		}
	}
}

// Done marks a step done.
func (p *Preparation) Done(step ProjectStep) { p.set(step, ProjectStepDone, "") }

// Fail marks a step failed, with its cause.
func (p *Preparation) Fail(step ProjectStep, cause string) { p.set(step, ProjectStepFailed, cause) }

// Resume makes the failed steps pending again, for a new attempt; the done ones stay done.
func (p *Preparation) Resume() {
	for i := range p.steps {
		if p.steps[i].Status == ProjectStepFailed {
			p.steps[i].Status, p.steps[i].Cause = ProjectStepPending, ""
		}
	}
}

// Next returns the first pending step. A failed step stops the preparation: none is next.
func (p *Preparation) Next() (ProjectStep, bool) {
	for _, s := range p.steps {
		switch s.Status {
		case ProjectStepFailed:
			return "", false
		case ProjectStepPending:
			return s.Step, true
		}
	}
	return "", false
}

// Ready tells whether every step is done.
func (p *Preparation) Ready() bool {
	for _, s := range p.steps {
		if s.Status != ProjectStepDone {
			return false
		}
	}
	return true
}
