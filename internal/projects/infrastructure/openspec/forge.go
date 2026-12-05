package openspec

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/gplanchat/susan/internal/projects/application"
)

// ForgeFiles is what ForgeValidator needs of the forge: the head of a branch, a file at a commit, and every file under a
// directory at a commit, as paths of the repository.
type ForgeFiles interface {
	Commit(ctx context.Context, repository, branch string) (sha string, found bool, err error)
	File(ctx context.Context, repository, ref, path string) (content []byte, found bool, err error)
	Tree(ctx context.Context, repository, ref, dir string) (paths []string, found bool, err error)
}

// ForgeValidator validates the change of an item in the repository of the item on the forge, at the head of Branch. It reads
// what `openspec validate` reads in a working copy (openspec/config.yaml, the folder of the change, and the main spec of each
// capability the change has a delta for), all at one commit, writes them to a temporary folder, and runs the command there.
type ForgeValidator struct {
	Files   ForgeFiles
	Branch  string        // "main" when empty: the branch the board reads the acceptance on
	Binary  string        // "openspec" by default
	Timeout time.Duration // 30 s by default, for the reads and the command together
}

var _ application.ChangeValidator = (*ForgeValidator)(nil)

// Valid returns true when the change passes `openspec validate --strict`, false when it does not pass or is not on the
// branch. A *application.ChangeRepositoryNotFoundError means the repository is empty or the forge shows no Branch in it.
func (v *ForgeValidator) Valid(ctx context.Context, repository, change string) (bool, error) {
	if !name.MatchString(change) {
		return false, nil
	}
	branch := v.Branch
	if branch == "" {
		branch = "main"
	}
	if repository == "" {
		return false, &application.ChangeRepositoryNotFoundError{Repository: repository, Branch: branch}
	}
	ctx, cancel := context.WithTimeout(ctx, timeoutOf(v.Timeout))
	defer cancel()
	sha, found, err := v.Files.Commit(ctx, repository, branch)
	if err != nil {
		return false, &ForgeReadError{Repository: repository, Err: err}
	}
	if !found {
		return false, &application.ChangeRepositoryNotFoundError{Repository: repository, Branch: branch}
	}
	files, found, err := v.read(ctx, repository, sha, change)
	if err != nil || !found {
		return false, err
	}
	dir, err := os.MkdirTemp("", "openspec-validate-")
	if err != nil {
		return false, &RunError{Err: err}
	}
	defer os.RemoveAll(dir) // ponytail: a folder left in the temporary directory is harmless
	for path, content := range files {
		target := filepath.Join(dir, filepath.FromSlash(path))
		if err := os.MkdirAll(filepath.Dir(target), 0o700); err != nil {
			return false, &RunError{Err: err}
		}
		if err := os.WriteFile(target, content, 0o600); err != nil {
			return false, &RunError{Err: err}
		}
	}
	return run(ctx, v.Binary, dir, change)
}

// read gives the files to validate the change with, by path of the repository. found is false when the change is not there.
func (v *ForgeValidator) read(ctx context.Context, repository, sha, change string) (map[string][]byte, bool, error) {
	folder := "openspec/changes/" + change
	paths, found, err := v.Files.Tree(ctx, repository, sha, folder)
	if err != nil {
		return nil, false, &ForgeReadError{Repository: repository, Err: err}
	}
	if !found || len(paths) == 0 {
		return nil, false, nil
	}
	wanted, capabilities := []string{"openspec/config.yaml"}, map[string]bool{}
	for _, path := range paths {
		rest, inside := strings.CutPrefix(path, folder+"/")
		if !inside || !safe(rest) {
			return nil, false, &UnsafePathError{Path: path}
		}
		wanted = append(wanted, path)
		if spec, ok := strings.CutPrefix(rest, "specs/"); ok {
			if capability, _, nested := strings.Cut(spec, "/"); nested && !capabilities[capability] {
				capabilities[capability] = true
				wanted = append(wanted, "openspec/specs/"+capability+"/spec.md")
			}
		}
	}
	files := map[string][]byte{}
	for _, path := range wanted {
		content, found, err := v.Files.File(ctx, repository, sha, path)
		if err != nil {
			return nil, false, &ForgeReadError{Repository: repository, Err: err}
		}
		if found {
			files[path] = content
		}
	}
	return files, true, nil
}

// safe says whether a relative path read from the forge stays inside the folder it is joined to.
func safe(path string) bool {
	if path == "" || strings.ContainsAny(path, "\\\x00") {
		return false
	}
	for _, segment := range strings.Split(path, "/") {
		if segment == "" || segment == "." || segment == ".." {
			return false
		}
	}
	return true
}

// ForgeReadError means the files of the change could not be read on the forge, so nothing was validated. The cause is chained.
type ForgeReadError struct {
	Repository string
	Err        error
}

func (*ForgeReadError) Error() string {
	return "The files of the change could not be read on the forge: see the cause."
}
func (e *ForgeReadError) Unwrap() error { return e.Err }

// UnsafePathError means the forge listed a path in the folder of the change that would land outside it on disk. Nothing
// was written.
type UnsafePathError struct{ Path string }

func (*UnsafePathError) Error() string {
	return "The forge listed a path that leaves the folder of the change."
}
