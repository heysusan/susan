package forgejo_test

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/gplanchat/susan/internal/operator/application"
	"github.com/gplanchat/susan/internal/operator/infrastructure/forgejo"
)

var _ application.PullRequestForge = (*forgejo.Admin)(nil)

// pullForge serves acme/shop, default branch trunk, its branches with how many commits each has that trunk does not hold,
// its open pull requests, and records the pull requests it opens.
type pullForge struct {
	ahead    map[string]int    // branch → commits ahead of trunk
	proposal map[string]string // branch → content of openspec/changes/feat-cart/proposal.md
	open     []map[string]any  // open pull requests
	create   int               // status of POST /pulls; 0: 201
	created  []map[string]any
	raced    map[string]any // listed as open once POST /pulls answered: another caller opened it meanwhile
}

func (f *pullForge) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Header.Get("Authorization") != "token admin-token" {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	path := strings.TrimPrefix(r.URL.EscapedPath(), "/api/v1")
	switch {
	case r.Method == http.MethodGet && path == "/repos/acme/shop":
		w.Write([]byte(`{"full_name":"acme/shop","default_branch":"trunk"}`))
	case r.Method == http.MethodGet && strings.HasPrefix(path, "/repos/acme/shop/branches/"):
		if _, ok := f.ahead[strings.TrimPrefix(path, "/repos/acme/shop/branches/")]; !ok {
			http.NotFound(w, r)
			return
		}
		w.Write([]byte(`{"name":"x"}`))
	case r.Method == http.MethodGet && strings.HasPrefix(path, "/repos/acme/shop/compare/trunk..."):
		_ = json.NewEncoder(w).Encode(map[string]int{"total_commits": f.ahead[strings.TrimPrefix(path, "/repos/acme/shop/compare/trunk...")]})
	case r.Method == http.MethodGet && path == "/repos/acme/shop/contents/openspec/changes/feat-cart/proposal.md":
		c, ok := f.proposal[r.URL.Query().Get("ref")]
		if !ok {
			http.NotFound(w, r)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"type": "file", "encoding": "base64", "sha": "s", "content": base64.StdEncoding.EncodeToString([]byte(c))})
	case r.Method == http.MethodGet && path == "/repos/acme/shop/pulls":
		if r.URL.Query().Get("state") != "open" {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		_ = json.NewEncoder(w).Encode(f.open)
	case r.Method == http.MethodPost && path == "/repos/acme/shop/pulls":
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		f.created = append(f.created, body)
		if f.create != 0 {
			if f.raced != nil {
				f.open = append(f.open, f.raced)
			}
			w.WriteHeader(f.create)
			return
		}
		w.WriteHeader(http.StatusCreated)
		w.Write([]byte(`{"number":7,"html_url":"https://forge.example/acme/shop/pulls/7"}`))
	default:
		http.NotFound(w, r)
	}
}

func pullAdmin(t *testing.T, f *pullForge) *forgejo.Admin {
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	return &forgejo.Admin{BaseURL: srv.URL, Token: "admin-token"}
}

func pr(number int, head, base string) map[string]any {
	return map[string]any{"number": number, "html_url": "https://forge.example/acme/shop/pulls/" + strconv.Itoa(number),
		"head": map[string]string{"ref": head}, "base": map[string]string{"ref": base}}
}

var cart = application.PullRequestRequest{Repository: "acme/shop", Head: "feat/cart", Change: "feat-cart", Item: "item-1", Link: "https://board.example/board"}

func TestOpenPullRequest(t *testing.T) {
	t.Run("opens the pull request into the default branch, titled by the proposal", func(t *testing.T) {
		f := &pullForge{ahead: map[string]int{"feat/cart": 3}, proposal: map[string]string{"feat/cart": "## Why\n\n# Cart checkout\n"}}
		got, err := pullAdmin(t, f).OpenPullRequest(context.Background(), cart)
		if err != nil {
			t.Fatal(err)
		}
		if got != (application.OpenedPullRequest{Number: 7, URL: "https://forge.example/acme/shop/pulls/7", Created: true}) {
			t.Fatalf("opened = %+v", got)
		}
		if len(f.created) != 1 {
			t.Fatalf("pull requests opened: %d", len(f.created))
		}
		body := f.created[0]
		if body["head"] != "feat/cart" || body["base"] != "trunk" || body["title"] != "Cart checkout" {
			t.Fatalf("request = %v", body)
		}
		if b, _ := body["body"].(string); !strings.Contains(b, "feat-cart") || !strings.Contains(b, "item-1") || !strings.Contains(b, "https://board.example/board") {
			t.Fatalf("description = %q", b)
		}
	})

	t.Run("a proposal without level-one heading titles the pull request by the change", func(t *testing.T) {
		f := &pullForge{ahead: map[string]int{"feat/cart": 1}, proposal: map[string]string{"feat/cart": "## Why\n\nBecause.\n"}}
		if _, err := pullAdmin(t, f).OpenPullRequest(context.Background(), cart); err != nil {
			t.Fatal(err)
		}
		if f.created[0]["title"] != "feat-cart" {
			t.Fatalf("title = %v", f.created[0]["title"])
		}
	})

	t.Run("an open pull request of the branch into the base is returned, none is opened", func(t *testing.T) {
		f := &pullForge{ahead: map[string]int{"feat/cart": 1}, open: []map[string]any{pr(3, "feat/cart", "other"), pr(4, "feat/cart", "trunk")}}
		got, err := pullAdmin(t, f).OpenPullRequest(context.Background(), cart)
		if err != nil {
			t.Fatal(err)
		}
		if got.Number != 4 || got.Created || len(f.created) != 0 {
			t.Fatalf("opened = %+v, created %d", got, len(f.created))
		}
	})

	t.Run("refusals", func(t *testing.T) {
		unknown := cart
		unknown.Repository = "acme/gone"
		cases := []struct {
			name string
			f    *pullForge
			req  application.PullRequestRequest
			want any
		}{
			{"unknown repository", &pullForge{}, unknown, new(*application.RepositoryUnknownError)},
			{"missing branch", &pullForge{ahead: map[string]int{}}, cart, new(*application.BranchMissingError)},
			{"nothing to merge", &pullForge{ahead: map[string]int{"feat/cart": 0}}, cart, new(*application.NothingToMergeError)},
			{"forge refusal", &pullForge{ahead: map[string]int{"feat/cart": 1}, create: http.StatusForbidden}, cart, new(*application.ForgeStatusError)},
		}
		for _, c := range cases {
			t.Run(c.name, func(t *testing.T) {
				_, err := pullAdmin(t, c.f).OpenPullRequest(context.Background(), c.req)
				if err == nil || !errors.As(err, c.want) {
					t.Fatalf("error = %v, want %T", err, c.want)
				}
			})
		}
	})

	t.Run("a pull request opened meanwhile (409) is returned", func(t *testing.T) {
		f := &pullForge{ahead: map[string]int{"feat/cart": 1}, create: http.StatusConflict, raced: pr(9, "feat/cart", "trunk")}
		got, err := pullAdmin(t, f).OpenPullRequest(context.Background(), cart)
		if err != nil {
			t.Fatal(err)
		}
		if got.Number != 9 || got.Created {
			t.Fatalf("opened = %+v", got)
		}
	})
}
