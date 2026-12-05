// Package projectdir reads the local stack of a project folder, without leaving the folder.
package projectdir

import (
	"errors"
	"io/fs"
	"os"
	"path"

	"github.com/gplanchat/susan/internal/factoryruntime"
	"github.com/gplanchat/susan/internal/susancli/domain"
)

const factoryPath = ".awf/factory.json"

// Reader reads .awf/factory.json and the files it lists from a local folder.
type Reader struct{}

// New returns a Reader.
func New() *Reader { return &Reader{} }

// Read opens dir and reads its local stack. The os.Root refuses a name or a symbolic link that leaves dir.
func (*Reader) Read(dir string) (domain.LocalStack, error) {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return domain.LocalStack{}, &domain.LocalStackError{Problem: domain.Unreadable, Dir: dir, Err: err}
	}
	defer root.Close()
	return read(root.FS())
}

func read(fsys fs.FS) (domain.LocalStack, error) {
	factory, err := fs.ReadFile(fsys, factoryPath)
	if errors.Is(err, fs.ErrNotExist) {
		return domain.LocalStack{}, &domain.LocalStackError{Problem: domain.NoFactoryFile, Err: err}
	}
	if err != nil {
		return domain.LocalStack{}, &domain.LocalStackError{Problem: domain.Unreadable, File: factoryPath, Err: err}
	}
	stack, err := factoryruntime.Read(factory, func(name string) ([]byte, bool, error) {
		if !fs.ValidPath(path.Clean(name)) {
			return nil, false, &domain.LocalStackError{Problem: domain.UnsafeName, File: name}
		}
		content, err := fs.ReadFile(fsys, name)
		if err == nil {
			return content, true, nil
		}
		// ponytail: on a read error, any symbolic link counts as unsafe; os.Root does not export its escape error.
		if info, lerr := fs.Lstat(fsys, name); lerr == nil && info.Mode()&fs.ModeSymlink != 0 {
			return nil, false, &domain.LocalStackError{Problem: domain.UnsafeName, File: name, Err: err}
		}
		if errors.Is(err, fs.ErrNotExist) {
			return nil, false, nil
		}
		return nil, false, &domain.LocalStackError{Problem: domain.Unreadable, File: name, Err: err}
	})
	var fre *factoryruntime.Error
	if errors.As(err, &fre) {
		return domain.LocalStack{}, &domain.LocalStackError{Problem: domain.LocalStackProblem(fre.Problem), File: fre.File, Err: err}
	}
	if err != nil {
		return domain.LocalStack{}, err
	}
	return domain.LocalStack{
		Compose:   stack.Compose,
		Files:     stack.Files,
		Profiles:  stack.Profiles,
		AllowRoot: stack.AllowRoot,
		Image:     stack.Image,
	}, nil
}
