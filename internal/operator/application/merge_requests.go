package application

import (
	"context"
	"errors"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/gplanchat/susan/internal/operator/domain"
)

// MergeForge opens, reads and merges the merge requests of a project on its forge, with the forge token of the project.
type MergeForge interface {
	// Merged tells whether commit holds nothing that base lacks, that is, whether it is already on base.
	Merged(ctx context.Context, repo, token, base, commit string) (bool, error)
	// Open returns the open merge request of branch into base, and opens it when there is none.
	Open(ctx context.Context, repo, token, branch, base string) (MergeRequest, error)
	Get(ctx context.Context, repo, token string, number int) (MergeRequest, error)
	// Merge fast-forwards base to commit, which must be the head of the request, and returns the merged commit.
	Merge(ctx context.Context, repo, token string, number int, commit string, deleteBranch bool) (string, error)
	DefaultBranch(ctx context.Context, repo, token string) (string, error)
}

// MergeRequest is a pull request of the forge. Settled is false while the forge checks its mergeability again.
type MergeRequest struct {
	Number     int
	Head       string
	HeadBranch string
	Base       string
	Settled    bool
}

// BranchNotMergeableError tells that a branch is neither a build branch nor docs/propose-<change>.
type BranchNotMergeableError struct{ Branch string }

func (*BranchNotMergeableError) Error() string {
	return "Only a build branch (feat/, fix/, change/...) or a docs/propose- branch can be merged from the board."
}

// MergeRequestNotFoundError tells that the forge has no merge request with this number.
type MergeRequestNotFoundError struct{ Number int }

func (*MergeRequestNotFoundError) Error() string {
	return "The forge has no merge request with this number."
}

// NotFastForwardError tells that the default branch moved since it was merged into the branch: nothing was merged.
type NotFastForwardError struct{}

func (*NotFastForwardError) Error() string {
	return "The default branch moved since the check: the forge cannot fast-forward it, nothing was merged."
}

// HeadMovedError tells that the head of the merge request is not the tested commit: nothing was merged.
type HeadMovedError struct{}

func (*HeadMovedError) Error() string {
	return "The branch moved since the check: its head is not the tested commit, nothing was merged."
}

// ForgeRefusedError tells that the forge refused a call with Status, for a reason the operator does not tell apart.
type ForgeRefusedError struct{ Status int }

func (*ForgeRefusedError) Error() string { return "The forge refused the call of the operator." }

// ForgeUnavailableError tells that the forge did not answer; the cause is chained.
type ForgeUnavailableError struct{ Err error }

func (*ForgeUnavailableError) Error() string   { return "The forge did not answer the operator." }
func (e *ForgeUnavailableError) Unwrap() error { return e.Err }

// MergeCheckingError tells that the forge is still checking the merge request and asks to try again later.
type MergeCheckingError struct{ Err error }

func (*MergeCheckingError) Error() string {
	return "The forge is still checking the merge request: try the merge again in a moment."
}
func (e *MergeCheckingError) Unwrap() error { return e.Err }

// MergePendingError tells that the head or the mergeability of the merge request did not settle in time, or that the
// wait ended with the context: nothing was merged. The cause, when there is one, is chained.
type MergePendingError struct{ Err error }

func (*MergePendingError) Error() string {
	return "The forge did not settle the merge request in time: nothing was merged, try the merge again later."
}
func (e *MergePendingError) Unwrap() error { return e.Err }

// Service opens, reads and merges the merge request of a change/ or docs/propose- branch of a project, with its forge
// token. Clock and Sleep are fields so that a test drives the wait of MergeAt.
type Service struct {
	Forge    MergeForge
	Tokens   ForgeTokens
	Projects ProjectSource
	Clock    func() time.Time
	// Sleep waits d, or less when ctx ends first.
	Sleep func(ctx context.Context, d time.Duration) error
	// GateToken reads the token of the gate account, used in place of Tokens for a project of GateProjects.
	GateToken    func(ctx context.Context) (string, error)
	GateProjects []domain.ProjectID
}

// changeTypes is the list of domain.ChangeTypes of the projects hexagon, in its order. The hexagons do not import each
// other: TestChangeTypesMatchTheProjects keeps the copy equal to the fixture of the projects hexagon.
var changeTypes = []string{"build", "chore", "ci", "docs", "feat", "fix", "perf", "refactor", "revert", "spike", "style", "test"}

// mergeableBranch matches the branches that the board merges: a build branch <type>/<name> of changeTypes,
// change/<change>, and docs/propose-<change>, which docs/ covers.
var mergeableBranch = regexp.MustCompile(`^(change|` + strings.Join(changeTypes, "|") + `)/[a-z0-9][a-z0-9-]*$`)

const (
	mergeWait = 60 * time.Second
	mergePoll = 2 * time.Second
)

func checkBranch(branch string) error {
	if !mergeableBranch.MatchString(branch) {
		return &BranchNotMergeableError{Branch: branch}
	}
	return nil
}

// target returns the repository and the forge token of the project.
func (s *Service) target(ctx context.Context, project domain.ProjectID) (string, string, error) {
	projects, err := s.Projects.Projects(ctx)
	if err != nil {
		return "", "", err
	}
	repo := ""
	for _, p := range projects {
		if p.Name == string(project) {
			repo = p.Repository
		}
	}
	if repo == "" {
		return "", "", &UnknownProjectError{Project: project}
	}
	if slices.Contains(s.GateProjects, project) {
		if s.GateToken == nil {
			return "", "", &GateNotConfiguredError{}
		}
		token, err := s.GateToken(ctx)
		if err != nil {
			return "", "", &GateNotConfiguredError{Err: err}
		}
		return repo, token, nil
	}
	token, err := s.Tokens.Token(ctx, project)
	if err != nil {
		return "", "", err
	}
	return repo, token, nil
}

// MergeState tells whether commit is already on the default branch, and the merged commit when it is.
func (s *Service) MergeState(ctx context.Context, project domain.ProjectID, branch, commit string) (bool, string, error) {
	if err := checkBranch(branch); err != nil {
		return false, "", err
	}
	repo, token, err := s.target(ctx, project)
	if err != nil {
		return false, "", err
	}
	base, err := s.Forge.DefaultBranch(ctx, repo, token)
	if err != nil {
		return false, "", err
	}
	merged, err := s.Forge.Merged(ctx, repo, token, base, commit)
	if err != nil || !merged {
		return false, "", err
	}
	return true, commit, nil
}

// OpenMergeRequest returns the open merge request of branch into the default branch, opened when there is none.
func (s *Service) OpenMergeRequest(ctx context.Context, project domain.ProjectID, branch string) (MergeRequest, error) {
	if err := checkBranch(branch); err != nil {
		return MergeRequest{}, err
	}
	repo, token, err := s.target(ctx, project)
	if err != nil {
		return MergeRequest{}, err
	}
	base, err := s.Forge.DefaultBranch(ctx, repo, token)
	if err != nil {
		return MergeRequest{}, err
	}
	return s.Forge.Open(ctx, repo, token, branch, base)
}

// MergeAt waits, 60 s at most, until the head of the request is commit and settled, then merges it, and returns the
// merged commit.
func (s *Service) MergeAt(ctx context.Context, project domain.ProjectID, number int, commit string) (string, error) {
	repo, token, err := s.target(ctx, project)
	if err != nil {
		return "", err
	}
	base, err := s.Forge.DefaultBranch(ctx, repo, token)
	if err != nil {
		return "", err
	}
	deadline := s.Clock().Add(mergeWait)
	for {
		r, err := s.Forge.Get(ctx, repo, token, number)
		if err != nil {
			return "", err
		}
		if err := checkBranch(r.HeadBranch); err != nil {
			return "", err
		}
		if r.Base != base {
			return "", &BranchNotMergeableError{Branch: r.Base}
		}
		late := !s.Clock().Before(deadline)
		if r.Head == commit && r.Settled {
			if err := ctx.Err(); err != nil {
				return "", &MergePendingError{Err: err}
			}
			merged, err := s.Forge.Merge(ctx, repo, token, number, commit, strings.HasPrefix(r.HeadBranch, "docs/propose-"))
			var checking *MergeCheckingError
			if !errors.As(err, &checking) {
				return merged, err
			}
			if late {
				return "", &MergePendingError{Err: err}
			}
		} else if late && r.Head == commit {
			return "", &MergePendingError{}
		} else if late {
			return "", &HeadMovedError{}
		}
		if err := s.Sleep(ctx, mergePoll); err != nil {
			return "", &MergePendingError{Err: err}
		}
	}
}
