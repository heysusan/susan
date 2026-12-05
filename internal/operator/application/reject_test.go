package application_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/gplanchat/susan/internal/operator/application"
	"github.com/gplanchat/susan/internal/operator/domain"
)

func rejection(project, run, field string) application.Rejection {
	return application.Rejection{Project: domain.ProjectID(project), Run: domain.RunID(run), Field: field}
}

func TestRejectInvalidFailsEachResourceTheRepositoryLeftOut(t *testing.T) {
	r := newRig(2, 2)
	r.rejects.pending = []application.Rejection{rejection("p", "bad-1", "startedAt"), rejection("q", "bad-2", "state")}

	got, err := r.op.RejectInvalid(context.Background())

	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || len(r.rejects.failed) != 2 {
		t.Fatalf("got %v, marked %v", got, r.rejects.failed)
	}
	for _, at := range r.rejects.failedAt {
		if !at.Equal(r.clock.now) {
			t.Errorf("marked at %v, want the clock %v", at, r.clock.now)
		}
	}
}

func TestRejectInvalidDoesNothingWhenNothingIsLeftOut(t *testing.T) {
	r := newRig(2, 2)

	got, err := r.op.RejectInvalid(context.Background())

	if err != nil || len(got) != 0 || len(r.rejects.failed) != 0 || r.logs.Len() != 0 {
		t.Errorf("got %v, %v, logs %q", got, err, r.logs)
	}
}

func TestRejectInvalidTwiceMarksEachResourceOnce(t *testing.T) {
	r := newRig(2, 2)
	r.rejects.pending = []application.Rejection{rejection("p", "bad-1", "startedAt")}

	_, _ = r.op.RejectInvalid(context.Background())
	got, err := r.op.RejectInvalid(context.Background())

	if err != nil || len(got) != 0 || len(r.rejects.failed) != 1 {
		t.Errorf("got %v, %v, marked %v", got, err, r.rejects.failed)
	}
}

func TestOneResourceThatCannotBeMarkedDoesNotStopTheOthers(t *testing.T) {
	r := newRig(2, 2)
	down := errors.New("conflict")
	r.rejects.failOn[domain.RunID("bad-1")] = down
	r.rejects.pending = []application.Rejection{rejection("p", "bad-1", "state"), rejection("p", "bad-2", "state")}

	got, err := r.op.RejectInvalid(context.Background())

	var dependency *application.DependencyError
	if !errors.As(err, &dependency) || dependency.Port != "rejections" || dependency.Op != "fail" || !errors.Is(err, down) {
		t.Errorf("got %v, want a DependencyError on rejections/fail that wraps the cause", err)
	}
	if len(got) != 1 || got[0].Run != "bad-2" {
		t.Errorf("got %v, want only bad-2 marked", got)
	}
}

func TestRejectInvalidReportsAStoreThatCannotListThem(t *testing.T) {
	r := newRig(2, 2)
	down := errors.New("connection refused")
	r.rejects.pendingErr = down

	_, err := r.op.RejectInvalid(context.Background())

	var dependency *application.DependencyError
	if !errors.As(err, &dependency) || dependency.Port != "rejections" || dependency.Op != "pending" || !errors.Is(err, down) {
		t.Errorf("got %v, want a DependencyError on rejections/pending", err)
	}
}

func TestEachRejectionIsLoggedWithItsProjectItsRunAndItsField(t *testing.T) {
	r := newRig(2, 2)
	r.rejects.pending = []application.Rejection{rejection("p", "bad-1", "startedAt")}

	_, _ = r.op.RejectInvalid(context.Background())

	line := r.logs.String()
	for _, want := range []string{`"level":"WARN"`, `"project":"p"`, `"run":"bad-1"`, `"field":"startedAt"`} {
		if !strings.Contains(line, want) {
			t.Errorf("the log lacks %s: %s", want, line)
		}
	}
	if strings.Contains(line, secret) {
		t.Errorf("the log carries an input value: %s", line)
	}
}
