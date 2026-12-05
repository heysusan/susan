package compose_test

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/gplanchat/susan/internal/operator/infrastructure/compose"
	"github.com/gplanchat/susan/internal/repoprep"
)

// The stack that « Préparer le dépôt » commits converts without warning nor refusal, without allow_root.
func TestPreparedStackIsAccepted(t *testing.T) {
	file := filepath.Join(t.TempDir(), "stack.compose.yaml")
	if err := os.WriteFile(file, []byte(repoprep.StackCompose), 0o600); err != nil {
		t.Fatal(err)
	}
	env, err := compose.Convert(context.Background(), compose.Request{Files: []string{file}})
	if err != nil {
		t.Fatal(err)
	}
	if len(env.Warnings) != 0 || len(env.Containers) != 1 {
		t.Fatalf("warnings %+v, containers %+v", env.Warnings, env.Containers)
	}
	c := env.Containers[0]
	if c.Name != "tools" || c.User == nil || *c.User == 0 || len(c.Exec) != 1 || c.Exec[0] != "sh" {
		t.Fatalf("got %+v", c)
	}
}
