package application

import (
	"context"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/gplanchat/susan/internal/projects/domain"
)

// ProjectRepository is a project of the operator and the repository it holds; Repository is empty when it has none.
type ProjectRepository struct {
	Project, Repository string
	Gated               bool // the default branch of the project moves only through the gate
}

// ProjectSource gives the list of the projects of the operator.
type ProjectSource interface {
	Projects(ctx context.Context) ([]ProjectRepository, error)
}

// ProjectDirectory keeps the last list of the projects read from Source and answers from it.
type ProjectDirectory struct {
	Source ProjectSource
	Log    *slog.Logger

	view       atomic.Pointer[directoryView]
	refreshing sync.Mutex // one read and swap at a time: a read begun before another must not replace the newer list
}

// directoryView is one list read from Source; it never changes once stored, so readers need no lock.
type directoryView struct {
	repositories map[string]string // project -> repository, projects with a repository only
	forge        []string          // repositories of the cluster forge, sorted, without duplicate
	projects     map[string]string // repository of the cluster forge in lower case -> the smallest project name holding it
	gated        map[string]bool   // gated projects
}

func newDirectoryView(projects []ProjectRepository) *directoryView {
	v := &directoryView{repositories: map[string]string{}, projects: map[string]string{}, gated: map[string]bool{}}
	for _, p := range projects {
		if p.Gated {
			v.gated[p.Project] = true
		}
		if p.Repository == "" {
			continue
		}
		v.repositories[p.Project] = p.Repository
		if !domain.IsExternalRepository(p.Repository) {
			v.forge = append(v.forge, p.Repository)
			key := strings.ToLower(p.Repository)
			if held, ok := v.projects[key]; !ok || p.Project < held {
				v.projects[key] = p.Project
			}
		}
	}
	slices.Sort(v.forge)
	v.forge = slices.Compact(v.forge)
	return v
}

func (v *directoryView) follows(repository string) bool {
	for _, r := range v.repositories {
		if r == repository {
			return true
		}
	}
	return false
}

// Refresh reads the list of Source; on failure the last list read stays. The refresh loop and the start of a run that prepared
// a project both call it: one refresh runs at a time, so a list read before a preparation never replaces the list read after
// it. Readers run concurrently.
func (d *ProjectDirectory) Refresh(ctx context.Context) error {
	d.refreshing.Lock()
	defer d.refreshing.Unlock()
	projects, err := d.Source.Projects(ctx)
	if err != nil {
		d.Log.WarnContext(ctx, "projects not read from the operator", "error", err)
		return err
	}
	next := newDirectoryView(projects)
	if previous := d.view.Swap(next); previous != nil {
		logged := map[string]bool{}
		for _, repository := range previous.repositories {
			if !logged[repository] && !next.follows(repository) {
				logged[repository] = true
				d.Log.InfoContext(ctx, "a repository is no longer followed", "repository", repository)
			}
		}
	}
	return nil
}

// Loaded says whether the directory has read the list of the projects once. Until then, Repository answers false for every
// project: a project with a repository cannot be told from one without.
func (d *ProjectDirectory) Loaded() bool { return d.view.Load() != nil }

// Repository gives the repository of a project, false for a project unlisted or without repository.
func (d *ProjectDirectory) Repository(project string) (string, bool) {
	v := d.view.Load()
	if v == nil {
		return "", false
	}
	repository, ok := v.repositories[project]
	return repository, ok
}

// ForgeRepositories gives the repositories of the cluster forge, without external ones, without duplicate, sorted.
func (d *ProjectDirectory) ForgeRepositories() []string {
	v := d.view.Load()
	if v == nil {
		return nil
	}
	return slices.Clone(v.forge)
}

// ProjectOf gives the project that holds a repository of the cluster forge, "owner/name" in any case. When several projects hold
// it, the smallest name answers, every time. It answers false for a repository no project holds and for an external one.
func (d *ProjectDirectory) ProjectOf(repository string) (string, bool) {
	v := d.view.Load()
	if v == nil {
		return "", false
	}
	project, ok := v.projects[strings.ToLower(repository)]
	return project, ok
}

// Gated says whether the project ref resolves to is gated; false for a reference that resolves to no listed project.
func (d *ProjectDirectory) Gated(ref string) bool {
	v := d.view.Load()
	return v != nil && v.gated[d.Name(ref)]
}

// Name gives the project ref resolves to, ref itself when it resolves to none.
func (d *ProjectDirectory) Name(ref string) string {
	if project, ok := d.ProjectOf(ref); ok {
		return project
	}
	return ref
}

// ProjectRef is what a project reference of an item stands for. Project is empty for a repository of the forge that no cluster
// project holds yet: it gets one at its first run.
type ProjectRef struct {
	Project, Repository string
}

// Resolve tells what the project of an item stands for: the name of a registered project with a repository, or the "owner/name"
// of a repository of the forge, registered or not yet. It answers false for a name that is neither, as a project unlisted or
// without repository.
func (d *ProjectDirectory) Resolve(ref string) (ProjectRef, bool) {
	if repository, ok := d.Repository(ref); ok {
		return ProjectRef{Project: ref, Repository: repository}, true
	}
	if !IsRepositoryName(ref) {
		return ProjectRef{}, false
	}
	project, _ := d.ProjectOf(ref)
	return ProjectRef{Project: project, Repository: ref}, true
}

// IsRepositoryName says whether ref has the shape "owner/name" of a repository of the forge.
func IsRepositoryName(ref string) bool {
	owner, name, ok := strings.Cut(ref, "/")
	return ok && owner != "" && name != "" && !strings.Contains(name, "/")
}
