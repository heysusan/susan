package projectdir

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"testing"
	"testing/fstest"

	"github.com/gplanchat/susan/internal/factoryruntime"
	"github.com/gplanchat/susan/internal/susancli/domain"
)

const factoryFile = ".awf/factory.json"

// spyFS records every name opened, so a test can prove that a file is not read. It implements Open only, so that
// fs.ReadFile goes through it.
type spyFS struct {
	fsys   fstest.MapFS
	opened []string
}

func (s *spyFS) Open(name string) (fs.File, error) {
	s.opened = append(s.opened, name)
	return s.fsys.Open(name)
}

func factory(content string) *fstest.MapFile { return &fstest.MapFile{Data: []byte(content)} }

func localStackError(t *testing.T, err error, want domain.LocalStackProblem) *domain.LocalStackError {
	t.Helper()
	var lse *domain.LocalStackError
	if !errors.As(err, &lse) {
		t.Fatalf("error = %v, want a *domain.LocalStackError", err)
	}
	if lse.Problem != want {
		t.Fatalf("Problem = %q, want %q", lse.Problem, want)
	}
	return lse
}

func TestReadMapsRuntimeFilesToComposeAndFilesAndIncludeToFilesOnly(t *testing.T) {
	got, err := read(fstest.MapFS{
		factoryFile: factory(`{"runtime": {"files": ["compose.yaml", "compose.dev.yaml"], "include": ["app.env"],
			"profiles": ["dev"], "allow_root": ["db"], "image": "agent:1"}}`),
		"compose.yaml":     {Data: []byte("services: {}")},
		"compose.dev.yaml": {Data: []byte("services: {api: {}}")},
		"app.env":          {Data: []byte("A=1")},
	})
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	want := domain.LocalStack{
		Compose:   []string{"compose.yaml", "compose.dev.yaml"},
		Files:     map[string]string{"compose.yaml": "services: {}", "compose.dev.yaml": "services: {api: {}}", "app.env": "A=1"},
		Profiles:  []string{"dev"},
		AllowRoot: []string{"db"},
		Image:     "agent:1",
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("stack = %+v, want %+v", got, want)
	}
}

func TestReadWithoutFactoryFileFailsWithNoFactoryFile(t *testing.T) {
	_, err := read(fstest.MapFS{"compose.yaml": {Data: []byte("services: {}")}})
	localStackError(t, err, domain.NoFactoryFile)
}

func TestReadOnMissingFolderFailsWithUnreadableAndChainedCause(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "missing")
	_, err := New().Read(dir)
	lse := localStackError(t, err, domain.Unreadable)
	if lse.Dir != dir {
		t.Errorf("Dir = %q, want %q", lse.Dir, dir)
	}
	if lse.File != "" {
		t.Errorf("File = %q, want empty", lse.File)
	}
	if !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("error = %v, want fs.ErrNotExist in the chain", err)
	}
}

func TestReadWithInvalidJSONFailsWithInvalidJSONAndChainedCause(t *testing.T) {
	_, err := read(fstest.MapFS{factoryFile: factory(`{"runtime": `)})
	localStackError(t, err, domain.InvalidJSON)
	var fre *factoryruntime.Error
	if !errors.As(err, &fre) {
		t.Errorf("error = %v, want a *factoryruntime.Error in the chain", err)
	}
	var syntax *json.SyntaxError
	if !errors.As(err, &syntax) {
		t.Errorf("error = %v, want a *json.SyntaxError in the chain", err)
	}
}

func TestReadWithoutRuntimeSectionFailsWithNoRuntime(t *testing.T) {
	_, err := read(fstest.MapFS{factoryFile: factory(`{"workflows": {}}`)})
	localStackError(t, err, domain.NoRuntime)
}

func TestReadImageWithoutFilesFailsWithImageWithoutFiles(t *testing.T) {
	_, err := read(fstest.MapFS{factoryFile: factory(`{"runtime": {"image": "agent:1"}}`)})
	localStackError(t, err, domain.ImageWithoutFiles)
}

func TestReadEmptyFilesWithoutImageGivesStackWithoutCompose(t *testing.T) {
	got, err := read(fstest.MapFS{factoryFile: factory(`{"runtime": {"files": [], "profiles": ["dev"]}}`)})
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if len(got.Compose) != 0 || len(got.Files) != 0 {
		t.Errorf("stack = %+v, want no compose and no file", got)
	}
	if !slices.Equal(got.Profiles, []string{"dev"}) {
		t.Errorf("Profiles = %v, want [dev]", got.Profiles)
	}
}

func TestReadListedFileAbsentFailsWithMissingFileAndItsName(t *testing.T) {
	_, err := read(fstest.MapFS{
		factoryFile:    factory(`{"runtime": {"files": ["compose.yaml", "compose.override.yaml"]}}`),
		"compose.yaml": {Data: []byte("services: {}")},
	})
	lse := localStackError(t, err, domain.MissingFile)
	if lse.File != "compose.override.yaml" {
		t.Errorf("File = %q, want compose.override.yaml", lse.File)
	}
}

func TestReadNameOutsideFolderFailsWithUnsafeNameWithoutReadingIt(t *testing.T) {
	for _, name := range []string{"../secrets.env", "/etc/passwd"} {
		t.Run(name, func(t *testing.T) {
			spy := &spyFS{fsys: fstest.MapFS{
				factoryFile:    factory(`{"runtime": {"files": ["compose.yaml"], "include": ["` + name + `"]}}`),
				"compose.yaml": {Data: []byte("services: {}")},
			}}
			_, err := read(spy)
			lse := localStackError(t, err, domain.UnsafeName)
			if lse.File != name {
				t.Errorf("File = %q, want %q", lse.File, name)
			}
			for _, opened := range spy.opened {
				if opened == name || opened == filepath.Clean(name) {
					t.Errorf("opened %q, want the file not read", opened)
				}
			}
		})
	}
}

func TestReadSymlinkOutsideFolderFailsWithUnsafeNameAndItsName(t *testing.T) {
	outside := filepath.Join(t.TempDir(), "secrets.env")
	if err := os.WriteFile(outside, []byte("TOKEN=x"), 0o600); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, ".awf"), 0o755); err != nil {
		t.Fatal(err)
	}
	files := map[string]string{
		factoryFile:    `{"runtime": {"files": ["compose.yaml"], "include": ["secrets.env"]}}`,
		"compose.yaml": "services: {}",
	}
	for name, content := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(outside, filepath.Join(dir, "secrets.env")); err != nil {
		t.Fatal(err)
	}
	_, err := New().Read(dir)
	lse := localStackError(t, err, domain.UnsafeName)
	if lse.File != "secrets.env" {
		t.Errorf("File = %q, want secrets.env", lse.File)
	}
}
