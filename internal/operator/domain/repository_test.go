package domain_test

import (
	"encoding/json"
	"errors"
	"os"
	"strings"
	"testing"

	"github.com/gplanchat/susan/internal/operator/domain"
)

// Scenario « Repository of the cluster forge ».
func TestRepositoryOfTheClusterForge(t *testing.T) {
	const input = "gplanchat/park-app"
	r, err := domain.ParseRepository(input)
	if err != nil {
		t.Fatalf("ParseRepository(%q) = %v, want no error", input, err)
	}
	if r.Forge() != "" {
		t.Errorf("Forge() = %q, want \"\"", r.Forge())
	}
	if r.External() {
		t.Error("External() = true, want false")
	}
	if r.String() != input {
		t.Errorf("String() = %q, want %q", r.String(), input)
	}
}

// Scenario « Repository of an external forge ».
func TestRepositoryOfAnExternalForge(t *testing.T) {
	for input, forge := range map[string]string{
		"github.com:org/app": "github.com",
		"gitlab.com:org/app": "gitlab.com",
	} {
		t.Run(input, func(t *testing.T) {
			r, err := domain.ParseRepository(input)
			if err != nil {
				t.Fatalf("ParseRepository(%q) = %v, want no error", input, err)
			}
			if r.Forge() != forge {
				t.Errorf("Forge() = %q, want %q", r.Forge(), forge)
			}
			if !r.External() {
				t.Error("External() = false, want true")
			}
			if r.String() != input {
				t.Errorf("String() = %q, want %q", r.String(), input)
			}
		})
	}
}

// Scenarios « Refused forms » and « Dot segments refused ».
func TestRepositoryRefusedForms(t *testing.T) {
	for _, input := range []string{"https://github.com/org/app", "park", "../app", "org/..", "./app"} {
		t.Run(input, func(t *testing.T) {
			_, err := domain.ParseRepository(input)
			var invalid *domain.InvalidRepositoryError
			if !errors.As(err, &invalid) {
				t.Fatalf("ParseRepository(%q) = %v, want *domain.InvalidRepositoryError", input, err)
			}
			if invalid.Repository != input {
				t.Errorf("Repository = %q, want %q", invalid.Repository, input)
			}
			if msg := err.Error(); msg == "" || strings.Contains(msg, input) {
				t.Errorf("Error() = %q, want a message that holds none of the input", msg)
			}
		})
	}
}

// The rule of the operator and the copy of nexusadm read the same cases.
func TestRepositoryFormsMatchNexusadm(t *testing.T) {
	data, err := os.ReadFile("../../../../nexus/cmd/nexusctl/testdata/repository-forms.json")
	if err != nil {
		t.Fatal(err)
	}
	var cases []struct {
		Input string `json:"input"`
		Valid bool   `json:"valid"`
	}
	if err := json.Unmarshal(data, &cases); err != nil {
		t.Fatal(err)
	}
	if len(cases) == 0 {
		t.Fatal("repository-forms.json holds no case")
	}
	for _, c := range cases {
		_, err := domain.ParseRepository(c.Input)
		if (err == nil) != c.Valid {
			t.Errorf("ParseRepository(%q) = %v, want valid %v", c.Input, err, c.Valid)
		}
	}
}
