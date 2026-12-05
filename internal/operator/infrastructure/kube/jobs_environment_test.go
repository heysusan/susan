package kube_test

import (
	"context"
	"errors"
	"slices"
	"testing"

	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	"github.com/gplanchat/susan/internal/operator/application"
	"github.com/gplanchat/susan/internal/operator/domain"
	"github.com/gplanchat/susan/internal/operator/infrastructure/kube"
)

func stackSpec(env domain.Environment) application.StartSpec {
	spec := startSpec()
	spec.Environment = &env
	spec.Repository = &domain.Repository{URL: "https://forge.test/proj-a.git", Ref: "ab12cd3"}
	return spec
}

func initNames(job batchv1.Job) []string { return names(job.Spec.Template.Spec.InitContainers) }

func TestTheServicesOfTheStackJoinTheJobAfterTheCollectorAndTheClone(t *testing.T) {
	job := started(t, stackSpec(environment()))
	// The collector comes first so it is up before anything runs; the clone comes before every service; db is waited for by
	// migrate and api, migrate is a one-shot, api and web are sidecars so the pod ends when the agent does. The push comes
	// last, so it is the first to stop.
	want := []string{"collector", "workspace-clone", "db", "migrate", "api", "web", "workspace-push"}
	if got := initNames(job); !slices.Equal(got, want) {
		t.Fatalf("init containers = %v, want %v", got, want)
	}
	if got := names(job.Spec.Template.Spec.Containers); !slices.Equal(got, []string{"agent"}) {
		t.Fatalf("containers = %v, want only the agent: a regular container would keep the Job running", got)
	}
	always := corev1.ContainerRestartPolicyAlways
	for _, c := range job.Spec.Template.Spec.InitContainers {
		oneShot := c.Name == "workspace-clone" || c.Name == "migrate"
		if oneShot == (c.RestartPolicy != nil && *c.RestartPolicy == always) {
			t.Errorf("%s: restartPolicy = %v, one-shot = %v", c.Name, c.RestartPolicy, oneShot)
		}
	}
}

func TestTheAgentStartsInTheClone(t *testing.T) {
	job := started(t, stackSpec(environment()))
	agent := job.Spec.Template.Spec.Containers[0]
	if got := envOf(agent)["NEXUS_AGENT_WORKDIR"].Value; got != "/state/work" {
		t.Errorf("working directory = %q", got)
	}
	if m := mountsOf(agent)["/state/work"]; m.Name != "env-repo" {
		t.Errorf("the clone is mounted as %+v", m)
	}
	clone := job.Spec.Template.Spec.InitContainers[1]
	if got := envOf(clone); got["REPO_URL"].Value != "https://forge.test/proj-a.git" || got["REPO_REF"].Value != "ab12cd3" {
		t.Errorf("clone environment = %+v", clone.Env)
	}
}

func TestVolumesOfTheStackCannotTakeTheNameOfAVolumeOfTheRun(t *testing.T) {
	env := environment()
	env.Volumes = append(env.Volumes, domain.Volume{Name: "state", Kind: domain.ScratchVolume})
	job := started(t, stackSpec(env))
	seen := map[string]bool{}
	for _, v := range job.Spec.Template.Spec.Volumes {
		if seen[v.Name] {
			t.Fatalf("volume %q is declared twice", v.Name)
		}
		seen[v.Name] = true
	}
	for _, own := range []string{"inputs", "tls", "journal", "socket", "state", "env-repo", "env-state"} {
		if !seen[own] {
			t.Errorf("volume %q is missing from %v", own, seen)
		}
	}
	agent := job.Spec.Template.Spec.Containers[0]
	if m := mountsOf(agent)["/state"]; m.Name != "state" {
		t.Errorf("the state of the run is mounted as %+v", m)
	}
}

func TestNoServiceOfTheStackMountsAVolumeOfTheRun(t *testing.T) {
	job := started(t, stackSpec(environment()))
	own := map[string]bool{"inputs": true, "tls": true, "journal": true, "socket": true, "state": true}
	for _, c := range job.Spec.Template.Spec.InitContainers {
		if c.Name == "collector" || c.Name == "workspace-clone" || c.Name == "workspace-push" { // they read the forge account: see workspace_clone_test.go and workspace_push_test.go
			continue
		}
		for _, m := range c.VolumeMounts {
			if own[m.Name] {
				t.Errorf("%s mounts %s, which belongs to the run", c.Name, m.Name)
			}
		}
		for _, e := range c.Env {
			if e.ValueFrom != nil {
				t.Errorf("%s reads %s from a Secret", c.Name, e.Name)
			}
		}
	}
}

func TestEveryServiceWithAHealthcheckHoldsTheAgentBack(t *testing.T) {
	job := started(t, stackSpec(environment()))
	for _, c := range job.Spec.Template.Spec.InitContainers {
		if c.Name == "db" && c.StartupProbe == nil {
			t.Error("db has a healthcheck: its startup probe holds the agent back")
		}
	}
}

func TestAStackWithoutRepositoryRefusesTheRunBeforeAnyTokenOrVolume(t *testing.T) {
	spec := stackSpec(environment())
	spec.Repository = nil
	tokens := &recordingTokens{}
	exec, c := jobsOn(interceptor.Funcs{}, tokens)
	err := exec.Start(context.Background(), spec)
	var missing *kube.MissingRepositoryError
	if !errors.As(err, &missing) {
		t.Fatalf("err = %v, want MissingRepositoryError", err)
	}
	if len(tokens.issued) != 0 {
		t.Error("a token was issued for a run that cannot start")
	}
	if _, err := journalOf(c, "proj-a", "run-1"); err == nil {
		t.Error("a journal volume exists for a run that cannot start")
	}
}

func TestAServiceCannotTakeTheNameOfAContainerOfTheRun(t *testing.T) {
	for _, name := range []string{"agent", "collector", "workspace-clone", "workspace-push"} {
		env := environment()
		env.Containers = append(env.Containers, domain.Container{Name: name, Image: "x"})
		tokens := &recordingTokens{}
		exec, _ := jobsOn(interceptor.Funcs{}, tokens)
		err := exec.Start(context.Background(), stackSpec(env))
		var reserved *kube.ReservedNameError
		if !errors.As(err, &reserved) || reserved.Service != name {
			t.Errorf("%s: err = %v, want ReservedNameError", name, err)
		}
		if len(tokens.issued) != 0 {
			t.Errorf("%s: a token was issued", name)
		}
	}
}

func TestARunWithoutAStackKeepsItsContainers(t *testing.T) {
	job := started(t, startSpec())
	if got := initNames(job); !slices.Equal(got, []string{"collector"}) {
		t.Fatalf("init containers = %v", got)
	}
	if len(job.Spec.Template.Spec.HostAliases) != 0 {
		t.Error("host aliases without a stack")
	}
	if _, ok := envOf(job.Spec.Template.Spec.Containers[0])["NEXUS_AGENT_WORKDIR"]; ok {
		t.Error("a working directory without a stack")
	}
}

// The volume of the clone belongs to root and git runs as 65532: without safe.directory, git refuses the repository
// ("dubious ownership") in the clone and in every step of the agent. The pod serves one run: the check protects nothing here.
func TestGitTrustsTheCloneInTheCloneAndInTheAgent(t *testing.T) {
	job := started(t, stackSpec(environment()))
	for _, c := range []corev1.Container{job.Spec.Template.Spec.InitContainers[1], job.Spec.Template.Spec.Containers[0]} {
		env := envOf(c)
		if env["GIT_CONFIG_KEY_0"].Value != "safe.directory" || env["GIT_CONFIG_VALUE_0"].Value != "*" {
			t.Errorf("%s: git configuration %v %v %v", c.Name, env["GIT_CONFIG_COUNT"], env["GIT_CONFIG_KEY_0"], env["GIT_CONFIG_VALUE_0"])
		}
	}
	if env := envOf(job.Spec.Template.Spec.InitContainers[1]); env["GIT_CONFIG_COUNT"].Value != "1" {
		t.Errorf("clone: GIT_CONFIG_COUNT = %v", env["GIT_CONFIG_COUNT"])
	}
}

// The workflows read the identity through git config (flow-accept names the reviewer with `git config user.name`), which the
// GIT_AUTHOR_* variables do not answer: the agent gets user.name and user.email after safe.directory, under one count.
func TestGitConfigNamesTheForgeAccountOfTheProjectInTheAgent(t *testing.T) {
	c := started(t, stackSpec(environment())).Spec.Template.Spec.Containers[0]
	env := envOf(c)
	for name, want := range map[string]string{
		"GIT_CONFIG_COUNT": "3", "GIT_CONFIG_KEY_0": "safe.directory", "GIT_CONFIG_VALUE_0": "*",
		"GIT_CONFIG_KEY_1": "user.name", "GIT_CONFIG_VALUE_1": "nexus-proj-a",
		"GIT_CONFIG_KEY_2": "user.email", "GIT_CONFIG_VALUE_2": "nexus-proj-a@nexus.invalid",
	} {
		if got := env[name].Value; got != want {
			t.Errorf("%s = %q, want %q", name, got, want)
		}
	}
	seen := map[string]bool{}
	for _, e := range c.Env {
		if seen[e.Name] {
			t.Errorf("%s is set twice", e.Name)
		}
		seen[e.Name] = true
	}
}

// The agent commits under the forge account of the project: without an identity, git refuses every commit of a workflow.
func TestTheAgentCommitsUnderTheForgeAccountOfTheProject(t *testing.T) {
	env := envOf(started(t, stackSpec(environment())).Spec.Template.Spec.Containers[0])
	for name, want := range map[string]string{
		"GIT_AUTHOR_NAME": "nexus-proj-a", "GIT_AUTHOR_EMAIL": "nexus-proj-a@nexus.invalid",
		"GIT_COMMITTER_NAME": "nexus-proj-a", "GIT_COMMITTER_EMAIL": "nexus-proj-a@nexus.invalid",
	} {
		if got := env[name].Value; got != want {
			t.Errorf("%s = %q, want %q", name, got, want)
		}
	}
}

// A resumed run with a stack gets the clone, the push and the model key like a first run, and resumes the workflow it names.
func TestAResumedRunWithAStackClonesAndResumesTheWorkflow(t *testing.T) {
	spec := stackSpec(environment())
	spec.Resume = &domain.Resume{Predecessor: "run-0", From: "check"}
	job := started(t, spec)
	if got := initNames(job); !slices.Contains(got, "workspace-clone") || !slices.Contains(got, "workspace-push") {
		t.Errorf("init containers = %v", got)
	}
	env := envOf(job.Spec.Template.Spec.Containers[0])
	if env["NEXUS_AGENT_WORKFLOW"].Value != spec.Workflow || env["NEXUS_AGENT_RESUME_FROM"].Value != "check" || env["NEXUS_AGENT_WORKDIR"].Value == "" {
		t.Errorf("agent env: %v", env)
	}
}
