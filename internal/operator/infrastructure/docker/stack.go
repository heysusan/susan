package docker

import (
	"context"

	"github.com/gplanchat/susan/internal/operator/application"
	"github.com/gplanchat/susan/internal/operator/domain"
)

// StackConverter converts a stack with Next, then applies the rules of the docker engine, which runs the services as
// containers of the Docker engine of the host. What the cluster leaves out with a warning but would reach the host here (a
// path outside the repository, the network, the processes or the devices of the host) refuses the run. A build whose context
// is in the repository is made by the engine: its warning goes. One outside the repository refuses the run.
type StackConverter struct{ Next application.StackConverter }

var _ application.StackConverter = StackConverter{}

// refusedOnDocker are the findings that the docker engine turns into refusals.
var refusedOnDocker = map[domain.Feature]string{
	domain.FeatureHostPath:    "the docker engine mounts nothing outside the repository: remove the mount from the stack of the run",
	domain.FeatureNetworkMode: "the services of a run share the network of the run: remove network_mode from the stack of the run",
	domain.FeaturePidIpc:      "the services of a run do not share the processes of the host: remove pid and ipc from the stack of the run",
	domain.FeatureDevices:     "the devices of the host are not given to a run: remove devices from the stack of the run",
}

func (c StackConverter) Convert(ctx context.Context, stack domain.Stack) (domain.Environment, error) {
	env, err := c.Next.Convert(ctx, stack)
	if err != nil {
		return env, err
	}
	built := map[string]bool{}
	for _, ct := range env.Containers {
		built[ct.Name] = ct.Build != nil
	}
	findings := env.Warnings[:0]
	for _, w := range env.Warnings {
		if reason, ok := refusedOnDocker[w.Feature]; ok {
			w.Severity, w.Reason = domain.ErrorSeverity, reason
		}
		if w.Feature == domain.FeatureBuild {
			if built[w.Service] {
				continue // the engine builds it from the clone
			}
			w.Severity, w.Reason = domain.ErrorSeverity, "the build context is not a folder of the repository; the docker engine builds from the clone only"
		}
		findings = append(findings, w)
	}
	env.Warnings = findings
	return env, nil
}
