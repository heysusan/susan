package internal_test

import (
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

const module = "github.com/gplanchat/susan/internal/"

// Dependencies point inwards: domain <- application <- infrastructure and ui.
// A layer may import only the layers listed for it.
var allowed = map[string][]string{
	"domain":         {},
	"application":    {"domain"},
	"infrastructure": {"domain", "application"},
	"ui":             {"domain", "application"},
}

// Shared contracts belong to no bounded context: the generated nexus-collector wire protocol, and the rendering of the
// chart for the tests of the manifests, and the clone and push scripts that both engines of the operator run. They have no
// layers; only the outer layers (infrastructure, ui) may import them, never domain or application.
var shared = map[string]bool{"agentproto": true, "deploychart": true, "factoryruntime": true, "repoprep": true, "podexec": true, "workspace": true}

func TestLayersOnlyImportInwards(t *testing.T) {
	err := filepath.WalkDir(".", func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return err
		}
		parts := strings.Split(filepath.ToSlash(path), "/") // <context>/<layer>/...
		if len(parts) < 3 {
			return nil
		}
		context, layer := parts[0], parts[1]
		if shared[context] {
			return nil
		}
		rules, known := allowed[layer]
		if !known {
			t.Errorf("%s: %q is not a layer (domain, application, infrastructure, ui)", path, layer)
			return nil
		}
		file, err := parser.ParseFile(token.NewFileSet(), path, nil, parser.ImportsOnly)
		if err != nil {
			return err
		}
		for _, imp := range file.Imports {
			p, _ := strconv.Unquote(imp.Path.Value)
			if !strings.HasPrefix(p, module) {
				continue
			}
			rest := strings.Split(strings.TrimPrefix(p, module), "/")
			if shared[rest[0]] {
				if layer == "domain" || layer == "application" {
					t.Errorf("%s (%s) imports the shared contract %s: only infrastructure and ui may", path, layer, p)
				}
				continue
			}
			if len(rest) < 2 || rest[0] != context {
				t.Errorf("%s imports %s: a context does not import another context", path, p)
				continue
			}
			if !contains(rules, rest[1]) {
				t.Errorf("%s (%s) imports %s (%s): dependencies must point inwards", path, layer, p, rest[1])
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func contains(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}
