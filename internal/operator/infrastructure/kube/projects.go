package kube

import (
	"context"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/gplanchat/susan/internal/operator/application"
	"github.com/gplanchat/susan/internal/operator/domain"
)

// ProjectLabel marks a namespace as a project the operator serves.
const ProjectLabel = "nexus.dashboard/project"

// Namespaces tells the projects from the namespaces of the cluster: one namespace per project, labelled.
type Namespaces struct{ r client.Reader }

func NewNamespaces(r client.Reader) *Namespaces { return &Namespaces{r: r} }

func (n *Namespaces) Known(ctx context.Context, project domain.ProjectID) (bool, error) {
	var ns corev1.Namespace
	err := n.r.Get(ctx, client.ObjectKey{Name: string(project)}, &ns)
	if apierrors.IsNotFound(err) {
		return false, nil
	}
	if err != nil {
		return false, wrap("known", err)
	}
	return ns.Labels[ProjectLabel] == "true", nil
}

// ServedRuns is the repository restricted to the projects the operator serves. A WorkflowRun that anyone creates in
// another namespace is neither scheduled nor marked: it belongs to somebody else.
type ServedRuns struct {
	inner    *RunRepository
	projects application.Projects
}

func NewServedRuns(inner *RunRepository, projects application.Projects) *ServedRuns {
	return &ServedRuns{inner: inner, projects: projects}
}

// served answers for each project once per call.
type served struct {
	projects application.Projects
	known    map[domain.ProjectID]bool
}

func (s *served) is(ctx context.Context, project domain.ProjectID) (bool, error) {
	if known, ok := s.known[project]; ok {
		return known, nil
	}
	known, err := s.projects.Known(ctx, project)
	if err != nil {
		return false, err
	}
	s.known[project] = known
	return known, nil
}

func (r *ServedRuns) lookup() *served {
	return &served{projects: r.projects, known: map[domain.ProjectID]bool{}}
}

func (r *ServedRuns) Find(ctx context.Context, id domain.RunID) (*domain.Run, bool, error) {
	run, found, err := r.inner.Find(ctx, id)
	if err != nil || !found {
		return nil, false, err
	}
	ok, err := r.lookup().is(ctx, run.Project())
	if err != nil {
		return nil, false, wrap("find", err)
	}
	if !ok {
		return nil, false, nil
	}
	return run, true, nil
}

func (r *ServedRuns) Save(ctx context.Context, run *domain.Run) error { return r.inner.Save(ctx, run) }

func (r *ServedRuns) Open(ctx context.Context) ([]*domain.Run, error) {
	open, err := r.inner.Open(ctx)
	if err != nil {
		return nil, err
	}
	lookup := r.lookup()
	kept := open[:0]
	for _, run := range open {
		ok, err := lookup.is(ctx, run.Project())
		if err != nil {
			return nil, wrap("open", err)
		}
		if ok {
			kept = append(kept, run)
		}
	}
	return kept, nil
}

func (r *ServedRuns) All(ctx context.Context) ([]*domain.Run, error) {
	all, err := r.inner.All(ctx)
	if err != nil {
		return nil, err
	}
	lookup := r.lookup()
	kept := all[:0]
	for _, run := range all {
		ok, err := lookup.is(ctx, run.Project())
		if err != nil {
			return nil, wrap("all", err)
		}
		if ok {
			kept = append(kept, run)
		}
	}
	return kept, nil
}

// OfProject returns the runs of one project, none when the operator does not serve it.
func (r *ServedRuns) OfProject(ctx context.Context, project domain.ProjectID) ([]*domain.Run, error) {
	ok, err := r.lookup().is(ctx, project)
	if err != nil {
		return nil, wrap("of project", err)
	}
	if !ok {
		return nil, nil
	}
	return r.inner.OfProject(ctx, project)
}

func (r *ServedRuns) Pending(ctx context.Context) ([]application.Rejection, error) {
	pending, err := r.inner.Pending(ctx)
	if err != nil {
		return nil, err
	}
	lookup := r.lookup()
	kept := pending[:0]
	for _, rej := range pending {
		ok, err := lookup.is(ctx, rej.Project)
		if err != nil {
			return nil, wrap("pending", err)
		}
		if ok {
			kept = append(kept, rej)
		}
	}
	return kept, nil
}

func (r *ServedRuns) Fail(ctx context.Context, rej application.Rejection, at time.Time) error {
	return r.inner.Fail(ctx, rej, at)
}
