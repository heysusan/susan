package application

import (
	"context"
	"time"

	"github.com/gplanchat/susan/internal/susancli/domain"
)

// Submission is a request for a run. The input values go to the operator and nowhere else.
type Submission struct {
	Project  string
	Workflow string
	Inputs   map[string]string
	// Item names the item to link the run to; empty, the dashboard finds or creates it.
	Item string
	// Requester is the name of the system user, declarative; empty when the system does not give it.
	Requester string
}

// ListFilter narrows a listing; an empty field filters nothing.
type ListFilter struct {
	Project string
	State   string
}

// Dashboard is the dashboard that runs are asked of (docs/susan.md). Its errors are *DashboardError.
type Dashboard interface {
	Submit(ctx context.Context, s Submission) (domain.Submitted, error)
	Get(ctx context.Context, id string) (domain.Run, error)
	List(ctx context.Context, f ListFilter) ([]domain.Run, error)
	Cancel(ctx context.Context, id string) (domain.Run, error)
	// Follow calls yield for each event of the run until a terminal state, then returns nil. A stream that ends
	// before one is a *DashboardError.
	Follow(ctx context.Context, id string, yield func(domain.Event) error) error
	Usage(ctx context.Context, q UsageQuery) (domain.Usage, error)
	// CheckStack asks for a dry run of a stack: converted and checked, without a run.
	CheckStack(ctx context.Context, check domain.StackCheck) (domain.StackReport, error)
}

// StackSource reads the local stack of a project folder. Its errors are *domain.LocalStackError.
type StackSource interface {
	Read(dir string) (domain.LocalStack, error)
}

// UsageQuery asks for the consumption of a project; a zero Since or Until leaves the default to the operator.
type UsageQuery struct {
	Project      string
	Since, Until time.Time
}
