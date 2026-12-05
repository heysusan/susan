package compose

import (
	"context"
	"os"
	"path/filepath"

	"github.com/gplanchat/susan/internal/operator/domain"
)

// StackConverter converts a domain.Stack, whose files come in the request, by writing them to a folder of their own and
// reading them back as Compose does. The folder goes when the conversion ends. It implements application.StackConverter.
// Env holds the variables the engine sets for the interpolation, over the .env file of the repository; nil sets none.
type StackConverter struct{ Env map[string]string }

func NewStackConverter() *StackConverter { return &StackConverter{} }

func (c StackConverter) Convert(ctx context.Context, stack domain.Stack) (domain.Environment, error) {
	dir, err := os.MkdirTemp("", "nexus-stack-")
	if err != nil {
		return domain.Environment{}, &LoadError{Files: stack.Compose, cause: err}
	}
	defer os.RemoveAll(dir)
	for name, content := range stack.Files { // names are local: Stack.Validate refuses the others
		path := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			return domain.Environment{}, &LoadError{Files: stack.Compose, cause: err}
		}
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			return domain.Environment{}, &LoadError{Files: stack.Compose, cause: err}
		}
	}
	files := make([]string, len(stack.Compose))
	for i, name := range stack.Compose {
		files[i] = filepath.Join(dir, name)
	}
	return Convert(ctx, Request{Files: files, WorkingDir: dir, Profiles: stack.Profiles, AllowRoot: stack.AllowRoot, Env: c.Env})
}
