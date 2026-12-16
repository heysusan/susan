package wiring_test

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/gplanchat/susan/cmd/nexus-dashboard/wiring"
	projapp "github.com/gplanchat/susan/internal/projects/application"
)

// calls is the order in which the starter speaks to the directory, the preparer and the stack source.
type calls []string

// projectDirectory is a directory of the projects of the operator: refresh adds what the operator lists after a preparation.
type projectDirectory struct {
	log        *calls
	loaded     bool
	projects   map[string]string // project -> repository
	afterPrep  map[string]string // what Refresh adds
	refreshErr error
}

func (d *projectDirectory) Loaded() bool { return d.loaded }

func (d *projectDirectory) Repository(project string) (string, bool) {
	r, ok := d.projects[project]
	return r, ok
}

func (d *projectDirectory) ProjectOf(repository string) (string, bool) {
	for p, r := range d.projects {
		if strings.EqualFold(r, repository) {
			return p, true
		}
	}
	return "", false
}

func (d *projectDirectory) Refresh(context.Context) error {
	*d.log = append(*d.log, "refresh")
	if d.refreshErr != nil {
		return d.refreshErr
	}
	for p, r := range d.afterPrep {
		d.projects[p] = r
	}
	return nil
}

type preparer struct {
	log     *calls
	project string
	err     error
}

func (p *preparer) PrepareRepository(_ context.Context, repository string) (string, error) {
	*p.log = append(*p.log, "prepare "+repository)
	return p.project, p.err
}

type stacks struct{ log *calls }

func (s stacks) Stack(_ context.Context, project string) (*wiring.Stack, error) {
	*s.log = append(*s.log, "stack "+project)
	return &wiring.Stack{Compose: []string{"compose.yaml"}}, nil
}

func (s stacks) StackAt(_ context.Context, project, ref string) (*wiring.Stack, error) {
	*s.log = append(*s.log, "stack "+project+" at "+ref)
	return &wiring.Stack{Compose: []string{"compose.yaml"}}, nil
}

func preparing(dir *projectDirectory, prep *preparer, log *calls) (wiring.Starter, *fakeOp) {
	op := newOp()
	dir.log, prep.log = log, log
	return wiring.Starter{Op: op, Stacks: stacks{log: log}, Projects: dir, Preparer: prep}, op
}

// The first run of a repository that no cluster project holds prepares its project, reads the list of the projects again,
// then reads the stack and submits the run under the attributed name.
func TestTheFirstRunOfARepositoryPreparesItsProjectThenStartsUnderItsName(t *testing.T) {
	log := &calls{}
	dir := &projectDirectory{loaded: true, projects: map[string]string{"park": "gplanchat/park"}, afterPrep: map[string]string{"prj-7k3q9x2m": "gplanchat/shop"}}
	starter, op := preparing(dir, &preparer{project: "prj-7k3q9x2m"}, log)

	run, err := starter.Start(context.Background(), projapp.StartSpec{Project: "gplanchat/shop", Workflow: "factory/apply-change"})

	if err != nil || run.ID == "" {
		t.Fatalf("run %q, err %v", run.ID, err)
	}
	if want := (calls{"prepare gplanchat/shop", "refresh", "stack prj-7k3q9x2m"}); !slices.Equal(*log, want) {
		t.Errorf("calls %v, want %v", *log, want)
	}
	if len(op.submitted) != 1 || op.submitted[0].Project != "prj-7k3q9x2m" || op.submitted[0].Stack == nil {
		t.Errorf("submitted %+v, want one run of prj-7k3q9x2m with its stack", op.submitted)
	}
}

// A repository the directory maps to a project starts under that project, without preparation; a project name keeps today's
// path.
func TestARepositoryWithAProjectAndAProjectNameStartWithoutPreparation(t *testing.T) {
	for ref, want := range map[string]string{"GPlanchat/Park": "park", "park": "park", "legacy": "legacy"} {
		log := &calls{}
		dir := &projectDirectory{loaded: true, projects: map[string]string{"park": "gplanchat/park"}}
		starter, op := preparing(dir, &preparer{}, log)

		if _, err := starter.Start(context.Background(), projapp.StartSpec{Project: ref, Workflow: "w"}); err != nil {
			t.Fatalf("%s: %v", ref, err)
		}
		if wantLog := (calls{"stack " + want}); !slices.Equal(*log, wantLog) {
			t.Errorf("%s: calls %v, want %v", ref, *log, wantLog)
		}
		if op.submitted[0].Project != want {
			t.Errorf("%s: submitted under %q, want %q", ref, op.submitted[0].Project, want)
		}
	}
}

// Right after a restart the directory cannot tell a repository with a project from one without: nothing is prepared.
func TestARepositoryIsNotPreparedWhileTheDirectoryIsNotLoaded(t *testing.T) {
	log := &calls{}
	starter, op := preparing(&projectDirectory{projects: map[string]string{}}, &preparer{}, log)

	_, err := starter.Start(context.Background(), projapp.StartSpec{Project: "gplanchat/shop", Workflow: "w"})

	var notLoaded *wiring.ProjectDirectoryNotLoadedError
	if !errors.As(err, &notLoaded) || len(*log) != 0 || len(op.submitted) != 0 {
		t.Fatalf("err %v, calls %v, submitted %d; want a ProjectDirectoryNotLoadedError and nothing called", err, *log, len(op.submitted))
	}
}

// A refusal of the preparation reaches the person who starts the run, and no run is submitted.
func TestARefusedPreparationStartsNoRun(t *testing.T) {
	cause := errors.New("operator answer")
	for code, refused := range map[string]error{
		"repository_unknown":             &wiring.RepositoryUnknownError{Repository: "gplanchat/shop", Err: cause},
		"repository_external":            &wiring.RepositoryExternalError{Repository: "gplanchat/shop", Err: cause},
		"repository_invalid":             &wiring.RepositoryInvalidError{Repository: "gplanchat/shop", Err: cause},
		"project_not_ready":              &wiring.ProjectNotReadyError{Repository: "gplanchat/shop", Project: "prj-7k3q9x2m", Step: "forge-account", Cause: "500", Err: cause},
		"forge_refused":                  &wiring.ProjectForgeRefusedError{Repository: "gplanchat/shop", Err: cause},
		"admin_disabled":                 &wiring.ProjectPreparationDisabledError{Repository: "gplanchat/shop", Err: cause},
		"project_preparation_unanswered": &wiring.ProjectPreparationUnansweredError{Repository: "gplanchat/shop", Err: cause},
	} {
		log := &calls{}
		starter, op := preparing(&projectDirectory{loaded: true, projects: map[string]string{}}, &preparer{err: refused}, log)

		_, err := starter.Start(context.Background(), projapp.StartSpec{Project: "gplanchat/shop", Workflow: "w"})

		if !errors.Is(err, refused) || !errors.Is(err, cause) {
			t.Errorf("%s: err %v, want the refusal with its cause", code, err)
		}
		refusal(t, err, code)
		if len(op.submitted) != 0 || !slices.Equal(*log, calls{"prepare gplanchat/shop"}) {
			t.Errorf("%s: calls %v, submitted %d; want the preparation only", code, *log, len(op.submitted))
		}
	}
}

// A project the directory does not list after the preparation would start without its clone: the run is refused.
func TestAPreparedProjectTheDirectoryDoesNotListStartsNoRun(t *testing.T) {
	down := errors.New("operator down")
	for name, dir := range map[string]*projectDirectory{
		"refresh failed": {loaded: true, projects: map[string]string{}, refreshErr: down},
		"not listed":     {loaded: true, projects: map[string]string{}},
	} {
		log := &calls{}
		starter, op := preparing(dir, &preparer{project: "prj-7k3q9x2m"}, log)

		_, err := starter.Start(context.Background(), projapp.StartSpec{Project: "gplanchat/shop", Workflow: "w"})

		var unlisted *wiring.ProjectNotListedError
		if !errors.As(err, &unlisted) || unlisted.Project != "prj-7k3q9x2m" || unlisted.Repository != "gplanchat/shop" {
			t.Fatalf("%s: err %v, want a ProjectNotListedError", name, err)
		}
		if dir.refreshErr != nil && !errors.Is(err, down) {
			t.Errorf("%s: the cause is lost: %v", name, err)
		}
		refusal(t, err, "project_not_listed")
		if len(op.submitted) != 0 || slices.Contains(*log, "stack prj-7k3q9x2m") {
			t.Errorf("%s: calls %v, submitted %d; want no stack read and no run", name, *log, len(op.submitted))
		}
	}
}

// The board shows the failed step of a preparation; its cause stays in the error, for the log.
func TestAProjectNotReadyNamesTheFailedStep(t *testing.T) {
	err := &wiring.ProjectNotReadyError{Repository: "gplanchat/shop", Project: "prj-7k3q9x2m", Step: "forge-account", Cause: "The forge answered 500."}
	_, title, hint := err.Refusal()
	if !strings.Contains(title, "forge-account") || !strings.Contains(hint, "prj-7k3q9x2m") || strings.Contains(title+hint, "500") {
		t.Errorf("refusal %q, %q", title, hint)
	}
}
