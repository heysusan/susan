package application_test

import (
	"context"
	"testing"

	"github.com/gplanchat/susan/internal/projects/application"
)

// gatedDirectory is a directory loaded with the gated project susan, held in heysusan/susan-dev, and gladia, not gated.
func gatedDirectory(t *testing.T) *application.ProjectDirectory {
	t.Helper()
	d := newDirectory(&memorySource{projects: []application.ProjectRepository{
		{Project: "susan", Repository: "heysusan/susan-dev", Gated: true},
		{Project: "gladia", Repository: "heysusan/gladia"},
	}}, nil)
	if err := d.Refresh(context.Background()); err != nil {
		t.Fatal(err)
	}
	return d
}

// Spec branch-merge « Item referenced by its repository »: the operator name of a project and the "owner/name" of its
// repository, in any case, give the same answer.
func TestDirectoryGated(t *testing.T) {
	d := gatedDirectory(t)
	for _, c := range []struct {
		ref  string
		want bool
	}{
		{"susan", true},
		{"heysusan/SUSAN-dev", true},
		{"gladia", false},
		{"unknown", false},
	} {
		if got := d.Gated(c.ref); got != c.want {
			t.Errorf("Gated(%q) = %v, want %v", c.ref, got, c.want)
		}
	}
	if newDirectory(&memorySource{}, nil).Gated("susan") {
		t.Error("Gated before the first load = true, want false")
	}
}

// Spec branch-merge « Item referenced by its repository »: an item naming susan and one naming heysusan/susan-dev append to the
// same gate stream, named after the project.
func TestDirectoryName(t *testing.T) {
	d := gatedDirectory(t)
	for ref, want := range map[string]string{
		"heysusan/susan-dev": "susan",
		"susan":              "susan",
		"unknown":            "unknown",
	} {
		if got := d.Name(ref); got != want {
			t.Errorf("Name(%q) = %q, want %q", ref, got, want)
		}
	}
}
