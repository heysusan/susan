// Package podexec runs a command in another container of the current pod through the exec subresource of the Kubernetes API.
// The commands sent always have the same shape (Command, StopCommand), so a ValidatingAdmissionPolicy can recognise them
// and admit only the programs declared for the run.
package podexec

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/kubernetes/scheme"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/remotecommand"
	utilexec "k8s.io/client-go/util/exec"
)

// Script changes directory, records its process id, then replaces the shell with the program: the pid file names the
// process to stop. It is constant: the admission policy compares it word for word.
const Script = `cd "$1" && f=$2 && shift 2 && echo $$ >"$f" && exec "$@"`

// StopScript sends a signal ($2) to the process recorded in the pid file ($1), to its group first. Constant too.
const StopScript = `p=$(cat "$1") && { kill -s "$2" -- "-$p" || kill -s "$2" "$p"; } 2>/dev/null`

// ServiceWorkingDir is the folder a program of the cluster starts in: the working directory of its container, since no
// service mounts the clone where the agent works.
const ServiceWorkingDir = "."

// ProgramIndex is the position of the program in the command sent.
const ProgramIndex = 6

// Grace is how long a program has to leave after SIGTERM before it gets SIGKILL.
const Grace = 10 * time.Second

// AccessWait is how long an RBAC refusal is retried, for the Role that the operator limits to the pod.
const (
	AccessWait = 30 * time.Second
	retryEvery = 2 * time.Second
)

// Target names the container where the command runs.
type Target struct{ Namespace, Pod, Container string }

// Command builds ["sh", "-c", Script, "nexus-exec", dir, pidFile, programme, arguments...].
func Command(dir, pidFile string, argv []string) []string {
	return append([]string{"sh", "-c", Script, "nexus-exec", dir, pidFile}, argv...)
}

// StopCommand builds the command that sends signal (TERM, KILL) to the program Command started with that pid file.
func StopCommand(pidFile, signal string) []string {
	return []string{"sh", "-c", StopScript, "nexus-exec-stop", pidFile, signal}
}

// Streams connects the command to the client's streams. In may be nil.
type Streams struct {
	In       io.Reader
	Out, Err io.Writer
}

// ExecError means the API call failed (right denied, container missing, admission policy). It is not an exit code.
type ExecError struct {
	Target Target
	cause  error
}

func (*ExecError) Error() string   { return "the command could not be run in the container" }
func (e *ExecError) Unwrap() error { return e.cause }

// call runs one command in the container and returns its exit code; an error means the call itself failed.
type call func(ctx context.Context, command []string, s Streams) (int, error)

// Run executes argv in dir, in the target container, and returns the program's exit code. An error is returned only when
// the command could not run; a program that exits with a failure returns its code and a nil error. When ctx ends first,
// the program gets SIGTERM, then SIGKILL after Grace, and Run returns the code it ends with.
func Run(ctx context.Context, cfg *rest.Config, t Target, dir string, argv []string, s Streams) (int, error) {
	client, err := kubernetes.NewForConfig(cfg)
	if err != nil {
		return 0, &ExecError{Target: t, cause: err}
	}
	id := make([]byte, 8)
	if _, err := rand.Read(id); err != nil {
		return 0, &ExecError{Target: t, cause: err}
	}
	// ponytail: the pid file stays in /tmp of the service after the command; a clean-up call per command if /tmp fills.
	pidFile := PidFilePrefix + hex.EncodeToString(id) + ".pid"
	open := func(ctx context.Context, command []string, s Streams) (int, error) {
		req := client.CoreV1().RESTClient().Post().Resource("pods").Namespace(t.Namespace).Name(t.Pod).SubResource("exec").
			VersionedParams(&corev1.PodExecOptions{
				Container: t.Container, Command: command, Stdin: s.In != nil, Stdout: true, Stderr: true,
			}, scheme.ParameterCodec)
		spdy, err := remotecommand.NewSPDYExecutor(cfg, "POST", req.URL())
		if err != nil {
			return 0, err
		}
		ws, err := remotecommand.NewWebSocketExecutor(cfg, "GET", req.URL().String())
		if err != nil {
			return 0, err
		}
		exec, err := remotecommand.NewFallbackExecutor(ws, spdy, func(error) bool { return true })
		if err != nil {
			return 0, err
		}
		err = exec.StreamWithContext(ctx, remotecommand.StreamOptions{Stdin: s.In, Stdout: s.Out, Stderr: s.Err})
		var exit utilexec.ExitError
		switch {
		case err == nil:
			return 0, nil
		case errors.As(err, &exit):
			return exit.ExitStatus(), nil
		}
		return 0, err
	}
	// The Role of the run is limited to its pod by the operator's sweep, which can come a few seconds after the pod starts:
	// an RBAC refusal is retried for AccessWait. The refusal of an admission policy is not RBAC and is final.
	deadline := time.Now().Add(AccessWait)
	for {
		code, err := run(ctx, open, pidFile, dir, argv, s, Grace)
		switch {
		case err == nil:
			return code, nil
		case !deniedByRBAC(err) || time.Now().After(deadline) || ctx.Err() != nil:
			return 0, &ExecError{Target: t, cause: err}
		}
		select {
		case <-ctx.Done():
		case <-time.After(retryEvery):
		}
	}
}

// deniedByRBAC tells a missing right from an admission refusal: both are Forbidden, only RBAC says "cannot create".
func deniedByRBAC(err error) bool {
	return apierrors.IsForbidden(err) && strings.Contains(err.Error(), "cannot create resource")
}

// run starts the program, and when ctx ends before the program does, stops it by a second call. The stream of the
// program is never cut by ctx: it ends with the program, so the output it printed while leaving is relayed.
func run(ctx context.Context, do call, pidFile, dir string, argv []string, s Streams, grace time.Duration) (int, error) {
	stream, cut := context.WithCancel(context.WithoutCancel(ctx))
	defer cut()
	done := make(chan struct{})
	defer close(done)
	go func() {
		select {
		case <-done:
			return
		case <-ctx.Done():
		}
		signal := func(name string) {
			// The streams of the stop call are discarded: its output is not the program's.
			stop, end := context.WithTimeout(context.WithoutCancel(ctx), grace)
			defer end()
			_, _ = do(stop, StopCommand(pidFile, name), Streams{Out: io.Discard, Err: io.Discard})
		}
		signal("TERM")
		select {
		case <-done:
			return
		case <-time.After(grace):
		}
		signal("KILL")
		select {
		case <-done:
		case <-time.After(grace):
			cut() // the container does not answer: stop waiting for it
		}
	}()
	return do(stream, Command(dir, pidFile, argv), s)
}

// Trace is what one execution leaves in the output of the step: where, what, who, how it ended. It holds no environment
// value; the program's arguments are in it, as they are in the audit log of the API.
type Trace struct {
	Target   Target
	Account  string
	Argv     []string
	Exit     int
	Failed   bool // the call itself failed: Exit means nothing
	Duration time.Duration
}

// Line is the trace on one line, key=value, values quoted.
func (t Trace) Line() string {
	outcome := "exit=" + strconv.Itoa(t.Exit)
	if t.Failed {
		outcome = "exit=none call=failed"
	}
	return fmt.Sprintf("nexus-exec: pod=%q container=%q account=%q command=%q %s duration=%s",
		t.Target.Pod, t.Target.Container, t.Account, strings.Join(t.Argv, " "), outcome, t.Duration.Round(time.Millisecond))
}
