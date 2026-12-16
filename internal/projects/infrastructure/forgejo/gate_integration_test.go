package forgejo_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/gplanchat/susan/internal/projects/infrastructure/forgejo"
)

// compareBody is the shape of GET /repos/{owner}/{repo}/compare/{base}...{head} that task 1.1 recorded on Forgejo
// 17.0.1 (comment of susan/internal/operator/infrastructure/forgejo/gate.go): three keys only, a file entry with
// "filename" and "status" only, a rename as its new name "added" and its former name "removed", a path changed in two
// commits listed twice, and no paging ("page" and "limit" are ignored).
const compareBody = `{"commits":[{"sha":"c1","parents":[{"sha":"base"}]},{"sha":"c2","parents":[{"sha":"c1"}]}],` +
	`"files":[` +
	`{"filename":".awf/renamed.yaml","status":"added"},` +
	`{"filename":".awf/old.yaml","status":"removed"},` +
	`{"filename":".awf/gone.yaml","status":"removed"},` +
	`{"filename":".awf/languages.yaml","status":"modified"},` +
	`{"filename":"src/f2.txt","status":"modified"},` +
	`{"filename":"src/f2.txt","status":"modified"}` +
	`],"total_commits":2}`

const compareToken = "tok-5f1x"

func TestChangedPaths(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "token "+compareToken {
			http.Error(w, "bad token", http.StatusBadRequest)
			return
		}
		switch r.URL.Path {
		case "/api/v1/repos/gplanchat/susan/compare/base...head":
			_, _ = w.Write([]byte(compareBody))
		case "/api/v1/repos/gplanchat/broken/compare/base...head":
			w.WriteHeader(http.StatusInternalServerError)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	f := &forgejo.Forge{BaseURL: srv.URL, Token: compareToken}
	ctx := context.Background()

	t.Run("lists every path that the commits between the two refs change", func(t *testing.T) {
		paths, err := f.ChangedPaths(ctx, "gplanchat/susan", "base", "head")
		if err != nil {
			t.Fatalf("err = %v", err)
		}
		for _, want := range []string{".awf/gone.yaml", ".awf/languages.yaml", "src/f2.txt"} {
			if !slices.Contains(paths, want) {
				t.Errorf("paths = %v; want %q among them", paths, want)
			}
		}
		for _, p := range paths {
			if !slices.Contains([]string{".awf/renamed.yaml", ".awf/old.yaml", ".awf/gone.yaml", ".awf/languages.yaml", "src/f2.txt"}, p) {
				t.Errorf("paths = %v; %q is not a path of the answer", paths, p)
			}
		}
	})

	t.Run("a renamed file gives its new and its former name", func(t *testing.T) {
		paths, err := f.ChangedPaths(ctx, "gplanchat/susan", "base", "head")
		if err != nil {
			t.Fatalf("err = %v", err)
		}
		if !slices.Contains(paths, ".awf/renamed.yaml") || !slices.Contains(paths, ".awf/old.yaml") {
			t.Fatalf("paths = %v; want both .awf/renamed.yaml and .awf/old.yaml", paths)
		}
	})

	for _, c := range []struct {
		name       string
		repository string
		status     int
	}{
		{"a 404 gives an error that holds no token", "gplanchat/missing", http.StatusNotFound},
		{"a 500 gives an error that holds no token", "gplanchat/broken", http.StatusInternalServerError},
	} {
		t.Run(c.name, func(t *testing.T) {
			paths, err := f.ChangedPaths(ctx, c.repository, "base", "head")
			if err == nil {
				t.Fatalf("paths = %v, err = nil; want an error", paths)
			}
			if paths != nil {
				t.Errorf("paths = %v; want nil", paths)
			}
			var status *forgejo.StatusError
			if !errors.As(err, &status) || status.Status != c.status {
				t.Errorf("err = %#v; want a StatusError with status %d", err, c.status)
			}
			if strings.Contains(err.Error(), compareToken) {
				t.Errorf("err = %q holds the token", err.Error())
			}
		})
	}
}
