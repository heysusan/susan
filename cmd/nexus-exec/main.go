// Command nexus-exec runs a program in the container of a service of the run, with the program's input, output and exit code.
// Usage: nexus-exec [--timeout <duration>] <container> -- <program> [arguments...]. On SIGINT, SIGTERM or when the timeout
// ends, the program gets SIGTERM, then SIGKILL after ten seconds. With NEXUS_EXEC_ENDPOINT (docker engine), the operator runs
// the command, for the run NEXUS_AGENT_RUN_ID with its token NEXUS_AGENT_TOKEN; otherwise the API of the cluster does, in the
// pod NEXUS_POD_NAME of NEXUS_POD_NAMESPACE.
package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"syscall"
	"time"

	"k8s.io/client-go/rest"

	"github.com/gplanchat/susan/internal/podexec"
)

const (
	exitUsage = 64
	exitCall  = 70 // the API call failed: right denied, container missing, admission policy
)

func main() { os.Exit(run(os.Args[1:])) }

func run(args []string) int {
	var timeout time.Duration
	if len(args) >= 2 && args[0] == "--timeout" {
		d, err := time.ParseDuration(args[1])
		if err != nil || d <= 0 {
			fmt.Fprintln(os.Stderr, "nexus-exec: --timeout needs a positive duration such as 90s or 10m")
			return exitUsage
		}
		timeout, args = d, args[2:]
	}
	if len(args) < 3 || args[1] != "--" {
		fmt.Fprintln(os.Stderr, "usage: nexus-exec [--timeout <duration>] <container> -- <program> [arguments...]")
		return exitUsage
	}
	dir, err := os.Getwd()
	if err != nil {
		fmt.Fprintln(os.Stderr, "nexus-exec: current directory:", err)
		return exitCall
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if timeout > 0 {
		var end context.CancelFunc
		ctx, end = context.WithTimeout(ctx, timeout)
		defer end()
	}
	streams := podexec.Streams{Out: os.Stdout, Err: os.Stderr}
	if info, err := os.Stdin.Stat(); err == nil && info.Mode()&os.ModeCharDevice == 0 {
		streams.In = os.Stdin
	}
	target := podexec.Target{Namespace: os.Getenv("NEXUS_POD_NAMESPACE"), Pod: os.Getenv("NEXUS_POD_NAME"), Container: args[0]}
	started := time.Now()
	var code int
	switch endpoint := os.Getenv("NEXUS_EXEC_ENDPOINT"); {
	case endpoint != "":
		target.Pod = os.Getenv("NEXUS_AGENT_RUN_ID")
		call := podexec.OperatorCall(endpoint, target.Pod, os.Getenv("NEXUS_AGENT_TOKEN"), args[0])
		code, err = podexec.RunWith(ctx, call, dir, args[2:], streams)
	case target.Pod != "" && target.Namespace != "":
		cfg, cfgErr := rest.InClusterConfig()
		if cfgErr != nil {
			fmt.Fprintln(os.Stderr, "nexus-exec: no in-cluster configuration:", cfgErr)
			return exitCall
		}
		// No service mounts the clone at the folder of the agent (/state/work): the program runs in the working directory of
		// its container, as the docker engine does for a folder no mount holds.
		// ponytail: no translation of a sub-folder of the clone to the mount of the service; the operator would have to give
		// the mounts of each service to nexus-exec, as the docker engine reads them.
		code, err = podexec.Run(ctx, cfg, target, podexec.ServiceWorkingDir, args[2:], streams)
	default:
		fmt.Fprintln(os.Stderr, "nexus-exec: NEXUS_EXEC_ENDPOINT (docker engine), or NEXUS_POD_NAME and NEXUS_POD_NAMESPACE (cluster), are required")
		return exitUsage
	}
	trace := podexec.Trace{Target: target, Account: os.Getenv("NEXUS_EXEC_ACCOUNT"), Argv: args[2:], Exit: code, Failed: err != nil, Duration: time.Since(started)}
	fmt.Fprintln(os.Stderr, trace.Line())
	if err != nil {
		var refused *podexec.OperatorRefusedError
		if errors.As(err, &refused) {
			fmt.Fprintln(os.Stderr, "nexus-exec:", refused.Message)
			return exitCall
		}
		fmt.Fprintln(os.Stderr, "nexus-exec:", err, "-", unwrapped(err))
		return exitCall
	}
	return code
}

func unwrapped(err error) error {
	for {
		next := interface{ Unwrap() error }(nil)
		var ok bool
		if next, ok = err.(interface{ Unwrap() error }); !ok || next.Unwrap() == nil {
			return err
		}
		err = next.Unwrap()
	}
}
