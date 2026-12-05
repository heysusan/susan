package operatorclient_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gplanchat/susan/cmd/nexus-dashboard/operatorclient"
	"github.com/gplanchat/susan/cmd/nexus-dashboard/wiring"
	"github.com/gplanchat/susan/internal/operator/application"
	"github.com/gplanchat/susan/internal/operator/domain"
	"github.com/gplanchat/susan/internal/operator/ui/httpapi"
)

// repositories prepares the project of a repository as the test sets it, behind the real handler of the operator.
type repositories struct {
	asked   string
	created bool
	failAt  domain.ProjectStep
	err     error
	wait    time.Duration
}

func (*repositories) Prepare(context.Context, application.PrepareProject) (*domain.Preparation, error) {
	return nil, nil
}

func (r *repositories) PrepareRepository(ctx context.Context, repository string) (application.PreparedRepository, error) {
	r.asked = repository
	if r.wait > 0 {
		select {
		case <-time.After(r.wait):
		case <-ctx.Done():
		}
	}
	if r.err != nil {
		return application.PreparedRepository{}, r.err
	}
	p := domain.NewPreparation("prj-7k3q9x2m")
	for _, step := range p.Steps() {
		if step.Step == r.failAt {
			p.Fail(step.Step, "The forge answered 500 to the account call of the operator.")
			break
		}
		p.Done(step.Step)
	}
	return application.PreparedRepository{Preparation: p, Repository: repository, Created: r.created}, nil
}

func preparationRig(t *testing.T, prep httpapi.ProjectPreparer, admin bool) *operatorclient.Client {
	t.Helper()
	opts := httpapi.Options{Projects: prep}
	if admin {
		opts.Admin = httpapi.BearerToken("admin-token")
	}
	srv := httptest.NewServer(httpapi.NewHandler(nil, httpapi.BearerToken("operator-token"), opts))
	t.Cleanup(srv.Close)
	return &operatorclient.Client{BaseURL: srv.URL, Token: "operator-token"}
}

var _ wiring.RepositoryPreparer = (*operatorclient.Client)(nil)

// The client prepares the project of a repository with the token of the runs, and gives its name, created or existing.
func TestTheProjectOfARepositoryIsPreparedAndNamed(t *testing.T) {
	for _, created := range []bool{true, false} {
		prep := &repositories{created: created}
		c := preparationRig(t, prep, true)

		project, err := c.PrepareRepository(context.Background(), "gplanchat/shop")

		if err != nil || project != "prj-7k3q9x2m" || prep.asked != "gplanchat/shop" {
			t.Errorf("created %v: project %q, err %v, asked %q", created, project, err, prep.asked)
		}
	}
}

// Each refusal of the operator becomes the refusal of the dashboard that tells the person what to do; the answer of the
// operator stays the cause.
func TestARefusedPreparationIsATypedRefusalWithTheAnswerOfTheOperator(t *testing.T) {
	cases := map[string]struct {
		prep  httpapi.ProjectPreparer
		admin bool
		check func(error) bool
	}{
		"repository_unknown": {&repositories{err: &application.RepositoryUnknownError{Repository: "gplanchat/shop"}}, true,
			func(err error) bool {
				var e *wiring.RepositoryUnknownError
				return errors.As(err, &e) && e.Repository == "gplanchat/shop"
			}},
		"repository_external": {&repositories{err: &application.RepositoryExternalError{Repository: "gplanchat/shop"}}, true,
			func(err error) bool { var e *wiring.RepositoryExternalError; return errors.As(err, &e) }},
		"repository_invalid": {&repositories{err: &domain.InvalidRepositoryError{Repository: "gplanchat/shop"}}, true,
			func(err error) bool { var e *wiring.RepositoryInvalidError; return errors.As(err, &e) }},
		"project_not_ready": {&repositories{failAt: domain.ProjectStep("forge-account")}, true,
			func(err error) bool {
				var e *wiring.ProjectNotReadyError
				return errors.As(err, &e) && e.Project == "prj-7k3q9x2m" && e.Step == "forge-account" &&
					e.Cause == "The forge answered 500 to the account call of the operator." && e.Repository == "gplanchat/shop"
			}},
		"forge_refused": {&repositories{err: &application.ForgeStatusError{Call: "repository", Status: 500}}, true,
			func(err error) bool { var e *wiring.ProjectForgeRefusedError; return errors.As(err, &e) }},
		"admin_disabled": {&repositories{}, false,
			func(err error) bool { var e *wiring.ProjectPreparationDisabledError; return errors.As(err, &e) }},
	}
	for code, tc := range cases {
		c := preparationRig(t, tc.prep, tc.admin)

		_, err := c.PrepareRepository(context.Background(), "gplanchat/shop")

		if !tc.check(err) {
			t.Errorf("%s: err %v", code, err)
			continue
		}
		var status *operatorclient.StatusError
		if !errors.As(err, &status) || status.Code != code {
			t.Errorf("%s: the answer of the operator is not the cause: %v", code, err)
		}
		if got, _, _ := err.(interface {
			Refusal() (string, string, string)
		}).Refusal(); got != code {
			t.Errorf("%s: refusal code %q", code, got)
		}
	}
}

// An operator that does not answer within the time of a preparation, or cannot be reached, is told apart from a refusal.
func TestAPreparationWithoutAnswerIsUnanswered(t *testing.T) {
	slow := preparationRig(t, &repositories{wait: time.Second}, true)
	slow.Prepare = &http.Client{Timeout: 50 * time.Millisecond}
	down := &operatorclient.Client{BaseURL: "http://127.0.0.1:1", Token: "t"}

	for name, c := range map[string]*operatorclient.Client{"slow": slow, "down": down} {
		_, err := c.PrepareRepository(context.Background(), "gplanchat/shop")

		var unanswered *wiring.ProjectPreparationUnansweredError
		var request *operatorclient.RequestError
		if !errors.As(err, &unanswered) || unanswered.Repository != "gplanchat/shop" || !errors.As(err, &request) {
			t.Errorf("%s: err %v, want an unanswered preparation with its cause", name, err)
		}
	}
}

// A preparation waits longer than the other calls: the default timeout of the preparation is the one documented.
func TestThePreparationTimeoutIsSixtySeconds(t *testing.T) {
	if operatorclient.PrepareTimeout != 60*time.Second {
		t.Errorf("PrepareTimeout = %v", operatorclient.PrepareTimeout)
	}
}
