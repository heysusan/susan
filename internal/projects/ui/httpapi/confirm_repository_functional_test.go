package httpapi_test

import (
	"context"
	"testing"

	"github.com/gplanchat/susan/internal/projects/application"
)

// forgeValidator validates on the forge: the changes it holds per repository are valid, and a repository it does not hold
// is not on the forge.
type forgeValidator map[string]map[string]bool

func (v forgeValidator) Valid(_ context.Context, repository, change string) (bool, error) {
	changes, ok := v[repository]
	if !ok {
		return false, &application.ChangeRepositoryNotFoundError{Repository: repository, Branch: "main"}
	}
	return changes[change], nil
}

// confirmRig validates on a forge that holds acme/web with the valid change add-auth, and holds item-1 of the given project.
func confirmRig(t *testing.T, project string) *rig {
	t.Helper()
	r := newRig(t)
	r.svc.Validator = forgeValidator{"acme/web": {"add-auth": true}}
	status, body, _ := r.do(t, "POST", "/items", map[string]any{"type": "Task", "title": "Add authentication", "priority": "P1", "change": "add-auth", "project": project})
	if status != 201 {
		t.Fatalf("creation: %d %s, want 201", status, body)
	}
	return r
}

func TestConfirmationInTheRepositoryOfTheItem(t *testing.T) {
	t.Run("an item of any repository of the forge with a valid change moves to ready", func(t *testing.T) {
		r := confirmRig(t, "acme/web")

		status, body, _ := r.do(t, "POST", "/items/item-1/confirmation", nil)
		if status != 200 || statusOf(t, body) != "ready" {
			t.Fatalf("confirmation: %d %s, want 200 with status ready", status, body)
		}
	})

	for name, project := range map[string]string{"a project without repository": "gladia", "a repository not on the forge": "acme/gone"} {
		t.Run(name+" is answered no_forge_repository and stays in backlog", func(t *testing.T) {
			r := confirmRig(t, project)

			status, body, _ := r.do(t, "POST", "/items/item-1/confirmation", nil)
			if status != 422 {
				t.Fatalf("confirmation: %d %s, want 422", status, body)
			}
			if code := objectOf(t, body)["code"]; code != "no_forge_repository" {
				t.Errorf("confirmation answers the code %v, want no_forge_repository: %s", code, body)
			}

			status, body, _ = r.do(t, "GET", "/items/item-1", nil)
			if status != 200 || statusOf(t, body) != "backlog" {
				t.Errorf("detail: %d %s, want 200 with status backlog", status, body)
			}
		})
	}
}
