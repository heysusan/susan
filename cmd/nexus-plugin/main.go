// Command nexus-plugin is the AWF plugin that pushes the events of a run to the control plane and carries the ask and
// report operations.
package main

import "github.com/awf-project/cli/pkg/plugin/sdk"

func main() {
	sdk.Serve(&Dashboard{BasePlugin: sdk.BasePlugin{PluginName: "nexus", PluginVersion: "0.1.0"}})
}
