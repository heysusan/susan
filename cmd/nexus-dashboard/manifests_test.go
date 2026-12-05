package main

import (
	"strings"
	"testing"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/runtime"

	"github.com/gplanchat/susan/internal/deploychart"
	"github.com/gplanchat/susan/internal/runs/ui/webui"
)

// rendered is what the chart nexus-factory deploys with its default values.
func rendered(t *testing.T) []map[string]any {
	t.Helper()
	objects, err := deploychart.Render("../../deploy/helm/nexus-factory")
	if err != nil {
		t.Fatal(err)
	}
	out := make([]map[string]any, 0, len(objects))
	for _, o := range objects {
		out = append(out, o.Object)
	}
	return out
}

func deployment(t *testing.T) appsv1.Deployment {
	t.Helper()
	for _, doc := range rendered(t) {
		if doc["kind"] == "Deployment" && doc["metadata"].(map[string]any)["name"] == "nexus-dashboard" {
			var d appsv1.Deployment
			if err := runtime.DefaultUnstructuredConverter.FromUnstructured(doc, &d); err != nil {
				t.Fatal(err)
			}
			return d
		}
	}
	t.Fatal("the chart renders no Deployment nexus-dashboard")
	return appsv1.Deployment{}
}

// secretKeys lists the keys of each Secret the chart provides: the ones it renders, and the ones cert-manager writes
// for its Certificates (tls.crt, tls.key, ca.crt).
func secretKeys(t *testing.T) map[string]map[string]bool {
	t.Helper()
	keys := map[string]map[string]bool{}
	add := func(name string, names ...string) {
		if keys[name] == nil {
			keys[name] = map[string]bool{}
		}
		for _, k := range names {
			keys[name][k] = true
		}
	}
	for _, doc := range rendered(t) {
		switch doc["kind"] {
		case "Secret":
			name := doc["metadata"].(map[string]any)["name"].(string)
			for _, field := range []string{"data", "stringData"} {
				values, _ := doc[field].(map[string]any)
				for k := range values {
					add(name, k)
				}
			}
		case "Certificate":
			spec, _ := doc["spec"].(map[string]any)
			if name, ok := spec["secretName"].(string); ok {
				add(name, "tls.crt", "tls.key", "ca.crt")
			}
		}
	}
	return keys
}

// The settings of the manifest are the ones the binary reads, and they are enough for it to start.
func TestTheManifestSetsWhatTheBinaryReadsAndNothingElse(t *testing.T) {
	container := deployment(t).Spec.Template.Spec.Containers[0]
	values, read := map[string]string{}, map[string]bool{}
	for _, e := range container.Env {
		values[e.Name] = e.Value
	}
	// envFrom brings the Forgejo secret: its keys are set for the binary, with a placeholder value.
	values["FORGEJO_URL"], values["FORGEJO_TOKEN"], values["FORGEJO_WEBHOOK_SECRET"] = "x", "x", "x"
	getenv := func(name string) string { read[name] = true; return values[name] }
	files := func(path string) ([]byte, error) {
		if strings.HasSuffix(path, "/key") {
			return []byte(strings.Repeat("k", 32)), nil
		}
		return []byte("secret"), nil
	}

	cfg, err := parse(getenv, files)
	if err != nil {
		t.Fatalf("le binaire ne démarre pas avec ce manifeste : %v", err)
	}
	if cfg.Edition != webui.Nexus {
		t.Errorf("le chart déploie l'édition %q, pas nexus", cfg.Edition)
	}
	for _, e := range container.Env {
		if !read[e.Name] {
			t.Errorf("%s est posé par le manifeste et jamais lu par le binaire", e.Name)
		}
	}
}

// Every file the binary reads is in a volume of the pod, from a Secret and a key that the chart provides.
func TestTheFilesTheBinaryReadsAreMountedFromSecretsThatTheExampleDefines(t *testing.T) {
	spec := deployment(t).Spec.Template.Spec
	container := spec.Containers[0]
	// secretOf gives, for a volume and a file in it, the Secret and the key it comes from.
	secretOf := map[string]map[string][2]string{}
	for _, v := range spec.Volumes {
		files := map[string][2]string{}
		switch {
		case v.Secret != nil && len(v.Secret.Items) == 0:
			for key := range secretKeys(t)[v.Secret.SecretName] {
				files[key] = [2]string{v.Secret.SecretName, key}
			}
		case v.Secret != nil:
			for _, item := range v.Secret.Items {
				files[item.Path] = [2]string{v.Secret.SecretName, item.Key}
			}
		case v.Projected != nil:
			for _, source := range v.Projected.Sources {
				if source.Secret != nil {
					for _, item := range source.Secret.Items {
						files[item.Path] = [2]string{source.Secret.Name, item.Key}
					}
				}
			}
		}
		secretOf[v.Name] = files
	}
	keys := secretKeys(t)
	for _, e := range container.Env {
		if !strings.HasSuffix(e.Name, "_FILE") && e.Name != "NEXUS_OPERATOR_CA" {
			continue
		}
		var found bool
		for _, m := range container.VolumeMounts {
			dir, file := e.Value[:strings.LastIndex(e.Value, "/")], e.Value[strings.LastIndex(e.Value, "/")+1:]
			if m.MountPath != dir {
				continue
			}
			found = true
			source := secretOf[m.Name][file]
			if !m.ReadOnly || source[0] == "" || !keys[source[0]][source[1]] {
				t.Errorf("%s : volume %q, Secret %q, clé %q que le chart ne fournit pas", e.Name, m.Name, source[0], source[1])
			}
		}
		if !found {
			t.Errorf("%s : aucun volume monté sur le dossier de %s", e.Name, e.Value)
		}
	}
}

func TestThePodRunsWithoutPrivilegesOnAReadOnlyRootWithOneWriterOfTheDatabase(t *testing.T) {
	d := deployment(t)
	spec := d.Spec.Template.Spec

	if *d.Spec.Replicas != 1 || d.Spec.Strategy.Type != appsv1.RecreateDeploymentStrategyType {
		t.Errorf("réplicas %d, stratégie %s : la base SQLite n'a qu'un écrivain", *d.Spec.Replicas, d.Spec.Strategy.Type)
	}
	if spec.SecurityContext == nil || !*spec.SecurityContext.RunAsNonRoot || *spec.AutomountServiceAccountToken {
		t.Errorf("contexte du pod : %+v, jeton de compte monté : %v", spec.SecurityContext, *spec.AutomountServiceAccountToken)
	}
	for _, c := range append(append([]corev1.Container{}, spec.InitContainers...), spec.Containers...) {
		sc := c.SecurityContext
		if sc == nil || *sc.AllowPrivilegeEscalation || !*sc.ReadOnlyRootFilesystem || len(sc.Capabilities.Drop) != 1 || sc.Capabilities.Drop[0] != "ALL" {
			t.Errorf("%s : %+v", c.Name, sc)
		}
	}
}
