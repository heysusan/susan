package compose_test

import (
	"context"
	"os"
	"testing"

	"github.com/gplanchat/susan/internal/operator/domain"
	"github.com/gplanchat/susan/internal/operator/infrastructure/compose"
)

func TestAStackIsConvertedFromItsFilesWithoutTheOutsideWorld(t *testing.T) {
	t.Setenv("DB_PASSWORD", "from-the-operator-process")
	stack := domain.Stack{
		Compose: []string{"compose.yaml", "override/compose.yaml"},
		Files: map[string]string{
			"compose.yaml":          "services:\n  db:\n    image: postgres\n    user: '999'\n    environment:\n      PASS: ${DB_PASSWORD:-unset}\n      HOST: ${DB_HOST}\n    volumes: ['./docker:/init:ro']\n",
			"override/compose.yaml": "services:\n  db:\n    environment:\n      EXTRA: yes\n",
			".env":                  "DB_HOST=from-the-dotenv\n",
		},
		Repository: domain.Repository{URL: "https://forge.test/r.git", Ref: "main"},
	}
	env, err := compose.NewStackConverter().Convert(context.Background(), stack)
	if err != nil {
		t.Fatal(err)
	}
	db := container(t, env, "db")
	vars := map[string]string{}
	for _, e := range db.Env {
		vars[e.Name] = e.Value
	}
	if vars["PASS"] != "unset" {
		t.Errorf("PASS = %q: the environment of the operator must not leak into the stack", vars["PASS"])
	}
	if vars["HOST"] != "from-the-dotenv" || vars["EXTRA"] != "yes" {
		t.Errorf("env = %v, want the .env file read and the override merged", vars)
	}
	if len(db.Mounts) != 1 || db.Mounts[0].SubPath != "docker" {
		t.Errorf("mounts = %+v, want the bind mount as a path of the clone", db.Mounts)
	}
}

func TestTheTemporaryFolderOfAConversionGoesAway(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("TMPDIR", tmp)
	stack := domain.Stack{Compose: []string{"c.yaml"}, Files: map[string]string{"c.yaml": "services:\n  a:\n    image: a\n    user: '1'\n"},
		Repository: domain.Repository{URL: "u", Ref: "r"}}
	if _, err := compose.NewStackConverter().Convert(context.Background(), stack); err != nil {
		t.Fatal(err)
	}
	if left, _ := os.ReadDir(tmp); len(left) != 0 {
		t.Errorf("left behind: %v", left)
	}
}

func TestFilesThatDoNotLoadReportTheLoadError(t *testing.T) {
	stack := domain.Stack{Compose: []string{"c.yaml"}, Files: map[string]string{"c.yaml": "services: [oops"}, Repository: domain.Repository{URL: "u", Ref: "r"}}
	_, err := compose.NewStackConverter().Convert(context.Background(), stack)
	if err == nil {
		t.Fatal("a broken file was accepted")
	}
}
