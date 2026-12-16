package application_test

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/gplanchat/susan/internal/operator/application"
	"github.com/gplanchat/susan/internal/operator/domain"
)

func gatePreparer(f *fakeForge, gated ...domain.ProjectID) *application.Preparer {
	return &application.Preparer{Cluster: &fakeCluster{}, Forge: f, Owner: "gplanchat", GateProjects: gated}
}

func repository(t *testing.T, s string) domain.RepositoryName {
	t.Helper()
	r, err := domain.ParseRepository(s)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

// Spec branch-merge « Gate account on the forge »: scenarios « Start of the operator », « Project not listed » and
// « Repository on an external forge ».
func TestEnsureGate(t *testing.T) {
	t.Run("a listed project gets nexus-gate as collaborator and its default branch protected", func(t *testing.T) {
		f := &fakeForge{branch: "trunk"}
		err := gatePreparer(f, "gladia", "susan").EnsureGate(context.Background(), "susan", repository(t, "heysusan/susan-dev"))
		if err != nil {
			t.Fatal(err)
		}
		want := []string{
			"AddCollaborator heysusan/susan-dev nexus-gate",
			"DefaultBranch heysusan/susan-dev",
			"ProtectBranch heysusan/susan-dev trunk nexus-gate",
		}
		if !slices.Equal(f.calls, want) {
			t.Errorf("forge calls = %q, want %q", f.calls, want)
		}
	})

	t.Run("a project not listed gets no forge call", func(t *testing.T) {
		f := &fakeForge{}
		if err := gatePreparer(f, "susan").EnsureGate(context.Background(), "gladia", repository(t, "heysusan/gladia")); err != nil {
			t.Fatal(err)
		}
		if len(f.calls) != 0 {
			t.Errorf("forge calls = %q, want none", f.calls)
		}
	})

	t.Run("a listed project on an external forge gets no forge call", func(t *testing.T) {
		f := &fakeForge{}
		if err := gatePreparer(f, "shop").EnsureGate(context.Background(), "shop", repository(t, "github.com:acme/shop")); err != nil {
			t.Fatal(err)
		}
		if len(f.calls) != 0 {
			t.Errorf("forge calls = %q, want none", f.calls)
		}
	})

	t.Run("a forge error gives a GateSetupError naming the project", func(t *testing.T) {
		cause := errors.New("forge down")
		f := &fakeForge{protectErr: cause}
		err := gatePreparer(f, "susan").EnsureGate(context.Background(), "susan", repository(t, "heysusan/susan-dev"))
		var setup *application.GateSetupError
		if !errors.As(err, &setup) {
			t.Fatalf("err = %v, want *GateSetupError", err)
		}
		if setup.Project != "susan" || !errors.Is(err, cause) {
			t.Errorf("GateSetupError{Project: %q, Err: %v}, want project susan wrapping %v", setup.Project, setup.Err, cause)
		}
	})
}

// Spec branch-merge « Gate account on the forge »: the operator sets the gate at the preparation of a project and fails it
// on an error.
func TestPrepareEnsuresTheGate(t *testing.T) {
	t.Run("the forge account step adds nexus-<project>, then sets the gate", func(t *testing.T) {
		f := &fakeForge{}
		p, err := gatePreparer(f, "park").Prepare(context.Background(), application.PrepareProject{Name: "park", APIKey: "k"})
		if err != nil {
			t.Fatal(err)
		}
		if !p.Ready() {
			t.Fatalf("steps = %+v, want all done", p.Steps())
		}
		want := []string{
			"AddCollaborator gplanchat/park nexus-park",
			"AddCollaborator gplanchat/park nexus-gate",
			"DefaultBranch gplanchat/park",
			"ProtectBranch gplanchat/park main nexus-gate",
		}
		if !slices.Equal(f.calls, want) {
			t.Errorf("forge calls = %q, want %q", f.calls, want)
		}
	})

	t.Run("a GateSetupError fails the step with nexus-<project> already added", func(t *testing.T) {
		f := &fakeForge{protectErr: errors.New("forge down")}
		p, err := gatePreparer(f, "park").Prepare(context.Background(), application.PrepareProject{Name: "park", APIKey: "k"})
		if err != nil {
			t.Fatal(err)
		}
		var step domain.PreparationStep
		for _, s := range p.Steps() {
			if s.Step == domain.StepForgeAccount {
				step = s
			}
		}
		if step.Status != domain.ProjectStepFailed || step.Cause != (&application.GateSetupError{}).Error() {
			t.Errorf("forge-account step = %+v, want failed with the cause of GateSetupError", step)
		}
		if !slices.Contains(f.collaborators, "gplanchat/park:nexus-park") {
			t.Errorf("collaborators = %q, want gplanchat/park:nexus-park added before the gate", f.collaborators)
		}
	})
}
