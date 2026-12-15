package domain

import (
	"slices"
	"strings"
)

// ChangeTypes is the type list of pack openspec-tdd 0.11.0, in its order: a new change name starts with one of them and
// a dash. testdata/change-types.json holds the same list for the dashboard.
var ChangeTypes = []string{"build", "chore", "ci", "docs", "feat", "fix", "perf", "refactor", "revert", "spike", "style", "test"}

// ChangeTypeOf splits a typed change name at its first dash: feat-dashboard-review gives feat, dashboard-review, true.
// A name whose first word is not a type, or with nothing after the dash, is untyped.
func ChangeTypeOf(change string) (changeType, name string, ok bool) {
	changeType, name, found := strings.Cut(change, "-")
	if !found || name == "" || !slices.Contains(ChangeTypes, changeType) {
		return "", "", false
	}
	return changeType, name, true
}

// ChangeBranches lists the build branch candidates of a change, in the order the pack picks them (flow.sh branch of
// 0.11.0): <type>/<name> for a typed name, feat/<change> for an untyped one, then change/<change>, the branch of the
// packs before 0.11, which the pack keeps while the first one does not exist. Nil for an empty name.
func ChangeBranches(change string) []string {
	if change == "" {
		return nil
	}
	first := "feat/" + change
	if changeType, name, ok := ChangeTypeOf(change); ok {
		first = changeType + "/" + name
	}
	return []string{first, "change/" + change}
}

// IsChangeBranch says whether a branch has the shape of a build branch (ChangeBranches): a change type or change, a slash,
// and a name. The drafting branch docs/propose-<change> is not one.
func IsChangeBranch(branch string) bool {
	prefix, name, ok := strings.Cut(branch, "/")
	if !ok || name == "" || strings.HasPrefix(branch, "docs/propose-") {
		return false
	}
	return prefix == "change" || slices.Contains(ChangeTypes, prefix)
}

// CheckDraftingName returns &UntypedChangeNameError{Change: change} when change is empty or untyped (ChangeTypeOf).
func CheckDraftingName(change string) error {
	if _, _, ok := ChangeTypeOf(change); !ok {
		return &UntypedChangeNameError{Change: change}
	}
	return nil
}
