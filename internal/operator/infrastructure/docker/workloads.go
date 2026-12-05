package docker

import (
	"context"
	"encoding/json"
	"net/http"

	"github.com/gplanchat/susan/internal/operator/application"
	"github.com/gplanchat/susan/internal/operator/domain"
)

var _ application.Workloads = (*Executor)(nil)

// failureLines is how many lines of the log of a container a failure of its services shows.
const failureLines = 30

// Observe tells what became of the container of a run whose agent fell silent. A container that the engine no longer
// holds is gone: the run is lost, since without nexus-collector nothing keeps its messages.
func (e *Executor) Observe(ctx context.Context, _ domain.ProjectID, id domain.RunID) (application.Workload, error) {
	status, body, err := e.call(ctx, "inspect", http.MethodGet, "/containers/"+ContainerName(id)+"/json", nil, "", nil)
	switch {
	case err != nil:
		return application.Workload{}, err
	case status == http.StatusNotFound:
		return application.Workload{Phase: application.WorkloadGone}, nil
	case status != http.StatusOK:
		return application.Workload{}, unexpected("inspect", status, body)
	}
	var inspected struct {
		State struct {
			Status   string
			ExitCode int
		}
		Config struct{ Labels map[string]string }
	}
	if err := json.Unmarshal(body, &inspected); err != nil {
		return application.Workload{}, &EngineError{Op: "inspect", Status: status, Err: err}
	}
	switch inspected.State.Status {
	case "exited", "dead":
		if inspected.State.ExitCode == 0 {
			return application.Workload{Phase: application.WorkloadSucceeded}, nil
		}
		if inspected.State.ExitCode == cloneFailedExit && inspected.Config.Labels[workspaceLabel] == "true" {
			// The repository refused the clone: awf never ran. The cause is the line of the clone.
			line, err := e.failure(ctx, ContainerName(id), 1)
			if err != nil {
				return application.Workload{}, err
			}
			return application.Workload{Phase: application.WorkloadFailed, ExitCode: cloneFailedExit,
				Cause: &domain.Cause{Reason: domain.ReasonWorkspaceClone, Message: line}}, nil
		}
		if inspected.State.ExitCode == stackFailedExit && inspected.Config.Labels[workspaceLabel] == "true" {
			// The services did not reach their state: awf never ran. The cause is the text the operator left.
			text, err := e.failure(ctx, ContainerName(id), failureLines)
			if err != nil {
				return application.Workload{}, err
			}
			return application.Workload{Phase: application.WorkloadFailed, ExitCode: stackFailedExit,
				Cause: &domain.Cause{Reason: ReasonStackServices, Message: text}}, nil
		}
		return application.Workload{Phase: application.WorkloadFailed, ExitCode: inspected.State.ExitCode}, nil
	}
	if inspected.Config.Labels[workspaceLabel] == "true" {
		// Until nexus-agent starts, the run clones and starts its services: no heartbeat is due yet.
		started, err := e.exists(ctx, ContainerName(id), startedMarker)
		if err != nil {
			return application.Workload{}, err
		}
		if !started {
			// The workspace clones, then the services start, both bounded. A workspace that ended before nexus-agent
			// started (killed, out of memory) never lets it start: the run is active, and its silence makes it lost.
			running, err := e.running(ctx, WorkspaceName(id))
			if err != nil {
				return application.Workload{}, err
			}
			if running {
				return application.Workload{Phase: application.WorkloadStarting}, nil
			}
		}
	}
	return application.Workload{Phase: application.WorkloadActive}, nil // created, running, paused or restarting
}

// running tells whether a container runs; one that is gone does not.
func (e *Executor) running(ctx context.Context, name string) (bool, error) {
	status, body, err := e.call(ctx, "inspect", http.MethodGet, "/containers/"+name+"/json", nil, "", nil)
	switch {
	case err != nil:
		return false, err
	case status == http.StatusNotFound:
		return false, nil
	case status != http.StatusOK:
		return false, unexpected("inspect", status, body)
	}
	var inspected struct{ State struct{ Running bool } }
	if err := json.Unmarshal(body, &inspected); err != nil {
		return false, &EngineError{Op: "inspect", Status: status, Err: err}
	}
	return inspected.State.Running, nil
}

// Projects are the projects that the docker engine serves, read from its configuration: there is no namespace to label.
type Projects []domain.ProjectID

var _ application.Projects = Projects(nil)

func (p Projects) Known(_ context.Context, project domain.ProjectID) (bool, error) {
	for _, served := range p {
		if served == project {
			return true, nil
		}
	}
	return false, nil
}
