package domain_test

import (
	"testing"

	"github.com/gplanchat/susan/internal/projects/domain"
)

func TestIsExternalRepository(t *testing.T) {
	cases := []struct {
		name       string
		repository string
		want       bool
	}{
		{"repository on GitHub is external", "github.com:org/app", true},
		{"repository on GitLab is external", "gitlab.com:org/app", true},
		{"repository of the cluster forge is not external", "gplanchat/park", false},
		{"forge host followed by a slash is not external", "github.com/org/app", false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := domain.IsExternalRepository(c.repository); got != c.want {
				t.Errorf("IsExternalRepository(%q) = %v, want %v", c.repository, got, c.want)
			}
		})
	}
}
