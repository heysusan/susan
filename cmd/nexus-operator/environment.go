package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"strings"

	"sigs.k8s.io/yaml"

	"github.com/gplanchat/susan/internal/operator/domain"
	"github.com/gplanchat/susan/internal/operator/infrastructure/compose"
	"github.com/gplanchat/susan/internal/operator/infrastructure/kube"
)

type listFlag []string

func (l *listFlag) String() string     { return strings.Join(*l, ",") }
func (l *listFlag) Set(v string) error { *l = append(*l, v); return nil }

const environmentUsage = `usage: nexus-operator environment convert -f compose.yaml [-f compose.override.yaml] [options]

Converts Compose files into the manifest of the pod that holds the services of a run. The manifest goes to the standard output,
the warnings (what the pod does not carry) to the standard error. Nothing is sent to a cluster.

  -f file         Compose file, repeatable, merged in order
  -workdir dir    folder of the project; its bind mounts become paths of the clone (default: folder of the first file)
  -profile name   Compose profile to enable, repeatable
  -allow-root svc service allowed to run as root, repeatable (any other needs a numeric user)
  -env K=V        value for the interpolation, repeatable, over the .env file
  -repo url       repository cloned into the pod (default: https://forge.invalid/project.git)
  -ref ref        branch, tag or commit to clone (default: main)
  -name name      pod name (default: run-environment)
  -namespace ns   pod namespace (default: default)
`

// environmentCommand runs "nexus-operator environment ...". Exit codes: 0 done (warnings included), 1 the files cannot be
// converted, 2 usage.
func environmentCommand(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 || args[0] != "convert" {
		fmt.Fprint(stderr, environmentUsage)
		return 2
	}
	fs := flag.NewFlagSet("environment convert", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	var files, profiles, envs, allowRoot listFlag
	fs.Var(&allowRoot, "allow-root", "")
	fs.Var(&files, "f", "")
	fs.Var(&profiles, "profile", "")
	fs.Var(&envs, "env", "")
	workdir := fs.String("workdir", "", "")
	repo := fs.String("repo", "https://forge.invalid/project.git", "")
	ref := fs.String("ref", "main", "")
	name := fs.String("name", "run-environment", "")
	namespace := fs.String("namespace", "default", "")
	if err := fs.Parse(args[1:]); err != nil || len(files) == 0 {
		fmt.Fprint(stderr, environmentUsage)
		return 2
	}
	values := map[string]string{}
	for _, kv := range envs {
		k, v, ok := strings.Cut(kv, "=")
		if !ok || k == "" {
			fmt.Fprintf(stderr, "-env wants K=V, got %q\n", kv)
			return 2
		}
		values[k] = v
	}

	env, err := compose.Convert(ctx, compose.Request{Files: files, WorkingDir: *workdir, Profiles: profiles, Env: values, AllowRoot: allowRoot})
	if err != nil {
		return failed(stderr, err)
	}
	printFindings(stderr, env)
	if err := env.Check(); err != nil {
		fmt.Fprintln(stderr, "error:", err)
		return 1
	}
	pod, err := kube.EnvironmentPod(env, kube.PodOptions{Name: *name, Namespace: *namespace, RepoURL: *repo, RepoRef: *ref})
	if err != nil {
		return failed(stderr, err)
	}
	manifest, err := yaml.Marshal(pod)
	if err != nil {
		return failed(stderr, err)
	}
	_, _ = stdout.Write(manifest)
	return 0
}

func printFindings(stderr io.Writer, env domain.Environment) {
	for _, w := range env.Warnings {
		service := w.Service
		if service == "" {
			service = "-"
		}
		line := fmt.Sprintf("%s: %s: %s: %s", w.Severity, service, w.Feature, w.Reason)
		if w.Detail != "" {
			line += " (" + w.Detail + ")"
		}
		fmt.Fprintln(stderr, line)
	}
}

func failed(stderr io.Writer, err error) int {
	fmt.Fprintln(stderr, "error:", err)
	for cause := errors.Unwrap(err); cause != nil; cause = errors.Unwrap(cause) {
		fmt.Fprintln(stderr, "  cause:", cause)
	}
	return 1
}
