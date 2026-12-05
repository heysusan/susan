// Package deploychart renders the chart nexus-factory of the repository in process, with the Helm engine, for the tests
// that check what the chart deploys: no helm binary, no cluster, no network. It renders the chart's own templates and
// leaves its subcharts out (kube-prometheus-stack, Loki, Tempo, Alloy), which git does not track.
package deploychart

import (
	"bytes"
	"errors"
	"io"
	"path/filepath"
	"sort"
	"strings"

	"helm.sh/helm/v3/pkg/chart/loader"
	"helm.sh/helm/v3/pkg/chartutil"
	"helm.sh/helm/v3/pkg/engine"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	utilyaml "k8s.io/apimachinery/pkg/util/yaml"
)

// Release is the name and namespace of the release the tests render, as on the nexus cluster.
const (
	Release   = "nexus"
	Namespace = "nexus-system"
)

// RenderError is a chart that cannot be loaded or rendered. Step names where; the cause is chained.
type RenderError struct {
	Step string
	Err  error
}

func (e *RenderError) Error() string { return "the chart nexus-factory could not be rendered" }
func (e *RenderError) Unwrap() error { return e.Err }

// Render renders the chart in dir with the values files given, later files taking precedence, and the API versions the
// chart requires of the cluster (cert-manager, Kueue, the Prometheus operator). It returns the objects in a stable order.
func Render(dir string, valuesFiles ...string) ([]unstructured.Unstructured, error) {
	chart, err := loader.Load(dir)
	if err != nil {
		return nil, &RenderError{Step: "load", Err: err}
	}
	chart.SetDependencies()
	values := map[string]any{}
	for _, file := range valuesFiles {
		read, err := chartutil.ReadValuesFile(file)
		if err != nil {
			return nil, &RenderError{Step: "values", Err: err}
		}
		values = chartutil.CoalesceTables(read.AsMap(), values)
	}
	caps := chartutil.DefaultCapabilities.Copy()
	caps.APIVersions = append(caps.APIVersions, "cert-manager.io/v1", "kueue.x-k8s.io/v1beta2", "monitoring.coreos.com/v1")
	renderValues, err := chartutil.ToRenderValues(chart, values, chartutil.ReleaseOptions{Name: Release, Namespace: Namespace, Revision: 1, IsInstall: true}, caps)
	if err != nil {
		return nil, &RenderError{Step: "values", Err: err}
	}
	files, err := engine.Render(chart, renderValues)
	if err != nil {
		return nil, &RenderError{Step: "render", Err: err}
	}
	names := make([]string, 0, len(files))
	for name := range files {
		if filepath.Ext(name) == ".yaml" {
			names = append(names, name)
		}
	}
	sort.Strings(names)
	var out []unstructured.Unstructured
	for _, name := range names {
		decoder := utilyaml.NewYAMLOrJSONDecoder(strings.NewReader(files[name]), 4096)
		for {
			var object map[string]any
			if err := decoder.Decode(&object); errors.Is(err, io.EOF) {
				break
			} else if err != nil {
				return nil, &RenderError{Step: "decode " + name, Err: err}
			}
			if len(object) > 0 {
				out = append(out, unstructured.Unstructured{Object: object})
			}
		}
	}
	return out, nil
}

// Manifest renders the objects back to one YAML stream, for a test that reads a file.
func Manifest(objects []unstructured.Unstructured) ([]byte, error) {
	var b bytes.Buffer
	for _, o := range objects {
		raw, err := o.MarshalJSON()
		if err != nil {
			return nil, err
		}
		b.Write(raw)
		b.WriteString("\n---\n")
	}
	return b.Bytes(), nil
}
