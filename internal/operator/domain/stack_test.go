package domain_test

import (
	"errors"
	"strings"
	"testing"

	"github.com/gplanchat/susan/internal/operator/domain"
)

func stackOf(files map[string]string, compose ...string) domain.Stack {
	return domain.Stack{Compose: compose, Files: files, Repository: domain.Repository{URL: "https://forge.test/r.git", Ref: "main"}}
}

func TestAStackIsValidatedBeforeItIsRead(t *testing.T) {
	cases := map[string]struct {
		stack   domain.Stack
		problem domain.StackProblem
		file    string
	}{
		"no compose file": {stackOf(nil), domain.NoComposeFile, ""},
		"file not given":  {stackOf(map[string]string{"a.yaml": ""}, "b.yaml"), domain.MissingFile, "b.yaml"},
		"parent folder":   {stackOf(map[string]string{"../x": "", "a.yaml": ""}, "a.yaml"), domain.UnsafeFileName, "../x"},
		"absolute path":   {stackOf(map[string]string{"/etc/passwd": "", "a.yaml": ""}, "a.yaml"), domain.UnsafeFileName, "/etc/passwd"},
		"too large":       {stackOf(map[string]string{"a.yaml": strings.Repeat("a", domain.MaxStackBytes+1)}, "a.yaml"), domain.StackTooLarge, ""},
		"no repository":   {domain.Stack{Compose: []string{"a.yaml"}, Files: map[string]string{"a.yaml": ""}}, domain.NoRepository, ""},
	}
	for name, c := range cases {
		var invalid *domain.InvalidStackError
		if err := c.stack.Validate(); !errors.As(err, &invalid) || invalid.Problem != c.problem || invalid.File != c.file {
			t.Errorf("%s: err = %v, want %s on %q", name, err, c.problem, c.file)
		}
	}
	ok := stackOf(map[string]string{"compose.yaml": "", ".env": "A=1", "docker/init.sql": ""}, "compose.yaml")
	if err := ok.Validate(); err != nil {
		t.Errorf("a valid stack: %v", err)
	}
}

func noRepository(files map[string]string, compose ...string) domain.Stack {
	return domain.Stack{Compose: compose, Files: files}
}

func problemOf(t *testing.T, err error) (domain.StackProblem, string) {
	t.Helper()
	var invalid *domain.InvalidStackError
	if !errors.As(err, &invalid) {
		t.Fatalf("err = %v, want an InvalidStackError", err)
	}
	return invalid.Problem, invalid.File
}

func TestAStackWithoutRepositoryPassesValidateFilesButNotValidate(t *testing.T) {
	stack := noRepository(map[string]string{"compose.yaml": ""}, "compose.yaml")
	if err := stack.ValidateFiles(); err != nil {
		t.Errorf("ValidateFiles: %v", err)
	}
	if problem, _ := problemOf(t, stack.Validate()); problem != domain.NoRepository {
		t.Errorf("Validate: problem = %s, want %s", problem, domain.NoRepository)
	}
}

func TestAStackWithoutComposeNorRepositoryFailsOnTheComposeFile(t *testing.T) {
	if problem, _ := problemOf(t, noRepository(nil).Validate()); problem != domain.NoComposeFile {
		t.Errorf("problem = %s, want %s", problem, domain.NoComposeFile)
	}
}

func TestAnUnsafeFileNameIsReportedBeforeTheMissingRepository(t *testing.T) {
	stack := noRepository(map[string]string{"../x": "", "a.yaml": ""}, "a.yaml")
	problem, file := problemOf(t, stack.Validate())
	if problem != domain.UnsafeFileName || file != "../x" {
		t.Errorf("err = %s on %q, want %s on %q", problem, file, domain.UnsafeFileName, "../x")
	}
}

func TestValidateFilesNamesTheComposeFileThatIsNotGiven(t *testing.T) {
	stack := noRepository(map[string]string{"a.yaml": ""}, "compose.yaml")
	problem, file := problemOf(t, stack.ValidateFiles())
	if problem != domain.MissingFile || file != "compose.yaml" {
		t.Errorf("err = %s on %q, want %s on %q", problem, file, domain.MissingFile, "compose.yaml")
	}
}
