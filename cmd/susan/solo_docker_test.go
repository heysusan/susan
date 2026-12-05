package main

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"reflect"
	"strings"
	"testing"
)

// runCall is one program launch that the fake runner received.
type runCall struct {
	name string
	args []string
}

// runReply is what the fake runner returns for one launch.
type runReply struct {
	out []byte
	err error
}

// fakeRunner records every launch and answers with the replies in order.
type fakeRunner struct {
	calls   []runCall
	replies []runReply
}

func (f *fakeRunner) run(_ context.Context, name string, args ...string) ([]byte, error) {
	f.calls = append(f.calls, runCall{name: name, args: append([]string(nil), args...)})
	if len(f.calls) > len(f.replies) {
		return nil, nil
	}
	r := f.replies[len(f.calls)-1]
	return r.out, r.err
}

var psArgs = []string{
	"ps", "-q",
	"--filter", "label=com.docker.compose.project=susan",
	"--filter", "label=com.docker.compose.service=dashboard",
	"--filter", "status=running",
}

func TestDockerTokenRunsPsThenExecWithExactArgumentsAndNoShell(t *testing.T) {
	f := &fakeRunner{replies: []runReply{{out: []byte("abc123\ndef456\n")}, {out: []byte("tok\n")}}}

	token, err := dockerToken(context.Background(), f.run, "susan")
	if err != nil {
		t.Fatalf("dockerToken: %v", err)
	}
	if strings.TrimSpace(string(token)) != "tok" {
		t.Errorf("token = %q, want tok", token)
	}
	want := []runCall{
		{name: "docker", args: psArgs},
		{name: "docker", args: []string{"exec", "abc123", "cat", "/keys/client-token"}},
	}
	if !reflect.DeepEqual(f.calls, want) {
		t.Errorf("calls = %#v, want %#v", f.calls, want)
	}
}

func TestDockerTokenEmptyPsListIsNotRunningWithoutExec(t *testing.T) {
	f := &fakeRunner{replies: []runReply{{out: []byte("")}}}

	_, err := dockerToken(context.Background(), f.run, "susan")
	var notRunning *SoloNotRunningError
	if !errors.As(err, &notRunning) {
		t.Fatalf("err = %v, want *SoloNotRunningError", err)
	}
	if notRunning.Project != "susan" {
		t.Errorf("Project = %q, want susan", notRunning.Project)
	}
	if len(f.calls) != 1 {
		t.Errorf("calls = %#v, want only docker ps", f.calls)
	}
}

func TestDockerTokenMissingDockerIsDockerMissing(t *testing.T) {
	missing := &exec.Error{Name: "docker", Err: exec.ErrNotFound}
	f := &fakeRunner{replies: []runReply{{err: fmt.Errorf("run docker: %w", missing)}}}

	_, err := dockerToken(context.Background(), f.run, "susan")
	var dockerMissing *SoloDockerMissingError
	if !errors.As(err, &dockerMissing) {
		t.Fatalf("err = %v, want *SoloDockerMissingError", err)
	}
}

func TestDockerTokenFailedExecIsNotRunningWithCauseAndNoStderrInMessage(t *testing.T) {
	cause := errors.New("Error response from daemon: secret-stderr-output")
	f := &fakeRunner{replies: []runReply{{out: []byte("abc123\n")}, {err: cause}}}

	_, err := dockerToken(context.Background(), f.run, "susan")
	var notRunning *SoloNotRunningError
	if !errors.As(err, &notRunning) {
		t.Fatalf("err = %v, want *SoloNotRunningError", err)
	}
	if !errors.Is(err, cause) {
		t.Errorf("err does not chain the docker exec failure")
	}
	if notRunning.Project != "susan" {
		t.Errorf("Project = %q, want susan", notRunning.Project)
	}
	if strings.Contains(err.Error(), "secret-stderr-output") {
		t.Errorf("message %q shows the docker error output", err.Error())
	}
}

func TestDockerTokenBlankExecOutputIsTokenMissing(t *testing.T) {
	f := &fakeRunner{replies: []runReply{{out: []byte("abc123\n")}, {out: []byte("  \n")}}}

	_, err := dockerToken(context.Background(), f.run, "susan")
	var tokenMissing *SoloTokenMissingError
	if !errors.As(err, &tokenMissing) {
		t.Fatalf("err = %v, want *SoloTokenMissingError", err)
	}
}
