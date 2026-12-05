package podexec

import (
	"context"
	"io"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestCommandHasAFixedShape(t *testing.T) {
	c := Command("/work", "/tmp/p.pid", []string{"phpunit", "--filter", "x y"})
	if c[0] != "sh" || c[1] != "-c" || c[2] != Script || c[3] != "nexus-exec" || c[4] != "/work" || c[5] != "/tmp/p.pid" {
		t.Fatalf("command = %q", c)
	}
	if c[ProgramIndex] != "phpunit" || c[ProgramIndex+2] != "x y" {
		t.Fatalf("program and arguments must follow the pid file unchanged: %q", c)
	}
}

func TestStopCommandHasAFixedShape(t *testing.T) {
	c := StopCommand("/tmp/p.pid", "TERM")
	if !slices.Equal(c, []string{"sh", "-c", StopScript, "nexus-exec-stop", "/tmp/p.pid", "TERM"}) {
		t.Fatalf("command = %q", c)
	}
}

// fakeContainer answers the calls of run: the program blocks until a signal in "leaves" arrives.
type fakeContainer struct {
	mu      sync.Mutex
	signals []string
	leaves  string // the signal after which the program ends; empty: it ends at once
	exited  chan int
}

func (f *fakeContainer) do(ctx context.Context, command []string, _ Streams) (int, error) {
	if command[3] == "nexus-exec-stop" {
		f.mu.Lock()
		f.signals = append(f.signals, command[5])
		leaves := f.leaves == command[5]
		f.mu.Unlock()
		if leaves {
			f.exited <- 143
		}
		return 0, nil
	}
	if f.leaves == "" {
		return 3, nil
	}
	select {
	case code := <-f.exited:
		return code, nil
	case <-ctx.Done():
		return 0, ctx.Err()
	}
}

func (f *fakeContainer) sent() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.signals)
}

func TestAProgramThatEndsOnItsOwnIsNeverSignalled(t *testing.T) {
	f := &fakeContainer{}
	code, err := run(context.Background(), f.do, "/tmp/p.pid", "/work", []string{"phpunit"}, Streams{Out: io.Discard, Err: io.Discard}, time.Second)
	if err != nil || code != 3 {
		t.Fatalf("code = %d, err = %v, want the exit code of the program", code, err)
	}
	if got := f.sent(); len(got) != 0 {
		t.Errorf("signals = %v", got)
	}
}

func TestACancellationAsksTheProgramToLeaveAndRelaysItsEnd(t *testing.T) {
	f := &fakeContainer{leaves: "TERM", exited: make(chan int, 1)}
	ctx, cancel := context.WithCancel(context.Background())
	go func() { time.Sleep(20 * time.Millisecond); cancel() }()

	code, err := run(ctx, f.do, "/tmp/p.pid", "/work", []string{"sleep", "99"}, Streams{Out: io.Discard, Err: io.Discard}, time.Second)

	if err != nil || code != 143 {
		t.Fatalf("code = %d, err = %v, want the code the program ends with", code, err)
	}
	if got := f.sent(); !slices.Equal(got, []string{"TERM"}) {
		t.Errorf("signals = %v, want SIGTERM alone: the program left", got)
	}
}

func TestAProgramThatIgnoresSIGTERMGetsSIGKILLAfterTheGrace(t *testing.T) {
	f := &fakeContainer{leaves: "KILL", exited: make(chan int, 1)}
	ctx, cancel := context.WithCancel(context.Background())
	go func() { time.Sleep(20 * time.Millisecond); cancel() }()

	start := time.Now()
	code, err := run(ctx, f.do, "/tmp/p.pid", "/work", []string{"sleep", "99"}, Streams{Out: io.Discard, Err: io.Discard}, 100*time.Millisecond)

	if err != nil || code != 143 {
		t.Fatalf("code = %d, err = %v", code, err)
	}
	if got := f.sent(); !slices.Equal(got, []string{"TERM", "KILL"}) {
		t.Errorf("signals = %v", got)
	}
	if time.Since(start) < 100*time.Millisecond {
		t.Error("SIGKILL came before the end of the grace")
	}
}

func TestTheTraceNamesPodContainerCommandAccountOutcomeAndDuration(t *testing.T) {
	line := Trace{
		Target: Target{Pod: "nexus-run-r1-abcde", Container: "pwa"}, Account: "nexus-exec-r1",
		Argv: []string{"npm", "ci"}, Exit: 1, Duration: 2500 * time.Millisecond,
	}.Line()
	for _, want := range []string{`pod="nexus-run-r1-abcde"`, `container="pwa"`, `account="nexus-exec-r1"`, `command="npm ci"`, "exit=1", "duration=2.5s"} {
		if !strings.Contains(line, want) {
			t.Errorf("%q misses %s", line, want)
		}
	}
	if strings.Contains(line, "\n") {
		t.Error("the trace must stay on one line")
	}
}

func TestAFailedCallIsNotTakenForAnExitCode(t *testing.T) {
	if line := (Trace{Failed: true}).Line(); !strings.Contains(line, "call=failed") || strings.Contains(line, "exit=0") {
		t.Errorf("line = %q", line)
	}
}
