package domain_test

import (
	"encoding/json"
	"errors"
	"os"
	"slices"
	"testing"

	"github.com/gplanchat/susan/internal/projects/domain"
)

// The type list of pack openspec-tdd 0.11.0 (CHANGE_TYPES of its openspec-tasks.mts), shared with the dashboard through
// testdata/change-types.json.
func TestChangeTypesFollowTheFixture(t *testing.T) {
	content, err := os.ReadFile("testdata/change-types.json")
	if err != nil {
		t.Fatal(err)
	}
	var want []string
	if err := json.Unmarshal(content, &want); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(domain.ChangeTypes, want) {
		t.Errorf("ChangeTypes = %v, want %v", domain.ChangeTypes, want)
	}
}

func TestChangeTypeOfTyped(t *testing.T) {
	cases := []struct{ change, wantType, wantName string }{
		{"feat-dashboard-review", "feat", "dashboard-review"},
		{"chore-openspec-tdd-0-11", "chore", "openspec-tdd-0-11"},
		{"fix-x", "fix", "x"},
	}
	for _, c := range cases {
		changeType, name, ok := domain.ChangeTypeOf(c.change)
		if !ok || changeType != c.wantType || name != c.wantName {
			t.Errorf("ChangeTypeOf(%q) = %q, %q, %v; want %q, %q, true", c.change, changeType, name, ok, c.wantType, c.wantName)
		}
	}
}

func TestChangeTypeOfUntyped(t *testing.T) {
	for _, change := range []string{"feat", "feat-", "feature-export", "export-csv", "Feat-x", ""} {
		if _, _, ok := domain.ChangeTypeOf(change); ok {
			t.Errorf("ChangeTypeOf(%q) is typed, want untyped", change)
		}
	}
}

// The build branch of pack 0.11.0 (flow.sh branch): <type>/<name> for a typed name, feat/<change> otherwise, and
// change/<change> of the packs before 0.11 as the fallback while the first one does not exist.
func TestChangeBranches(t *testing.T) {
	cases := []struct {
		change string
		want   []string
	}{
		{"chore-openspec-tdd-0-11", []string{"chore/openspec-tdd-0-11", "change/chore-openspec-tdd-0-11"}},
		{"export-csv", []string{"feat/export-csv", "change/export-csv"}},
		{"", nil},
	}
	for _, c := range cases {
		if got := domain.ChangeBranches(c.change); !slices.Equal(got, c.want) {
			t.Errorf("ChangeBranches(%q) = %v, want %v", c.change, got, c.want)
		}
	}
}

func TestIsChangeBranch(t *testing.T) {
	for name, want := range map[string]bool{
		"test/smoke-20261201-0059": true, "feat/export-csv": true, "change/export-csv": true,
		"main": false, "docs/propose-export-csv": false, "docs/readme": true, "feature/x": false, "test/": false, "export-csv": false,
	} {
		if got := domain.IsChangeBranch(name); got != want {
			t.Errorf("IsChangeBranch(%q) = %v, want %v", name, got, want)
		}
	}
}

// Design D1: drafting refuses an empty or untyped change name, and names it in a typed field.
func TestCheckDraftingNameRefusesUntyped(t *testing.T) {
	for _, change := range []string{"export-csv", "feat-", ""} {
		t.Run("untyped "+change, func(t *testing.T) {
			var untyped *domain.UntypedChangeNameError
			if err := domain.CheckDraftingName(change); !errors.As(err, &untyped) {
				t.Fatalf("CheckDraftingName(%q) = %v, want *UntypedChangeNameError", change, err)
			}
			if untyped.Change != change {
				t.Errorf("Change = %q, want %q", untyped.Change, change)
			}
		})
	}
	t.Run("typed", func(t *testing.T) {
		if err := domain.CheckDraftingName("feat-export-csv"); err != nil {
			t.Errorf("CheckDraftingName(feat-export-csv) = %v, want nil", err)
		}
	})
}
