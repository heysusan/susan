package deploychart_test

import (
	"bytes"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"sigs.k8s.io/yaml"
)

const copyJob = "../../deploy/forgejo-volume-copy/copy-job.sh"

// runCopyJob runs the copy script and returns its standard output, its standard error and its exit code.
func runCopyJob(t *testing.T, args ...string) (string, string, int) {
	t.Helper()
	cmd := exec.Command(copyJob, args...) // #nosec G204 -- script of the repository
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	err := cmd.Run()
	var exit *exec.ExitError
	switch {
	case err == nil:
		return stdout.String(), stderr.String(), 0
	case errors.As(err, &exit):
		return stdout.String(), stderr.String(), exit.ExitCode()
	default:
		t.Fatalf("copy-job.sh %v could not run: %v", args, err)
		return "", "", -1
	}
}

// documents splits a manifest on lines `---` and parses each non-empty document.
func documents(t *testing.T, name, manifest string) []unstructured.Unstructured {
	t.Helper()
	var objects []unstructured.Unstructured
	for _, doc := range strings.Split("\n"+manifest, "\n---\n") {
		if strings.TrimSpace(doc) == "" {
			continue
		}
		var object map[string]any
		if err := yaml.Unmarshal([]byte(doc), &object); err != nil {
			t.Fatalf("%s: document does not parse: %v\n%s", name, err, doc)
		}
		objects = append(objects, unstructured.Unstructured{Object: object})
	}
	return objects
}

func field(t *testing.T, name string, object map[string]any, path ...string) any {
	t.Helper()
	value, found, err := unstructured.NestedFieldNoCopy(object, path...)
	if err != nil || !found {
		t.Errorf("%s: no field %s (%v)", name, strings.Join(path, "."), err)
		return nil
	}
	return value
}

func TestTheCopyScriptPrintsTheJobOfEachPairOfVolumes(t *testing.T) {
	for _, c := range []struct {
		name, source, target, suffix string
		scratch                      bool
	}{
		{"to-replicated", "forgejo-data", "forgejo-data-replicated", "to-replicated", false},
		{"to-hostpath", "forgejo-data-replicated", "forgejo-data", "to-hostpath", false},
		{"rehearsal", "forgejo-data-replicated", "forgejo-data-rehearsal", "rehearsal", true},
	} {
		t.Run(c.name, func(t *testing.T) {
			stdout, stderr, code := runCopyJob(t, c.source, c.target)
			if code != 0 {
				t.Fatalf("%s: exit code %d, want 0; stderr: %s", c.name, code, stderr)
			}
			objects := documents(t, c.name, stdout)
			want := 1
			if c.scratch {
				want = 2
			}
			if len(objects) != want {
				t.Fatalf("%s: %d documents, want %d\n%s", c.name, len(objects), want, stdout)
			}
			if c.scratch {
				checkScratchClaim(t, c.name, objects[0])
			}
			checkCopyJob(t, c.name, objects[len(objects)-1], "forgejo-volume-copy-"+c.suffix, c.source, c.target)
		})
	}
}

func checkScratchClaim(t *testing.T, name string, pvc unstructured.Unstructured) {
	t.Helper()
	if pvc.GetKind() != "PersistentVolumeClaim" || pvc.GetName() != "forgejo-data-rehearsal" || pvc.GetNamespace() != "nexus-forge" {
		t.Errorf("%s: first document is %s/%s in %q, want PersistentVolumeClaim/forgejo-data-rehearsal in nexus-forge",
			name, pvc.GetKind(), pvc.GetName(), pvc.GetNamespace())
	}
	o := pvc.Object
	if modes, _ := field(t, name, o, "spec", "accessModes").([]any); len(modes) != 1 || modes[0] != "ReadWriteOnce" {
		t.Errorf("%s: accessModes = %v, want [ReadWriteOnce]", name, modes)
	}
	if class := field(t, name, o, "spec", "storageClassName"); class != "microk8s-hostpath" {
		t.Errorf("%s: storageClassName = %v, want microk8s-hostpath", name, class)
	}
	if size := field(t, name, o, "spec", "resources", "requests", "storage"); size != "10Gi" {
		t.Errorf("%s: storage request = %v, want 10Gi", name, size)
	}
}

func checkCopyJob(t *testing.T, name string, job unstructured.Unstructured, jobName, source, target string) {
	t.Helper()
	if job.GetKind() != "Job" || job.GetName() != jobName || job.GetNamespace() != "nexus-forge" {
		t.Errorf("%s: Job is %s/%s in %q, want Job/%s in nexus-forge", name, job.GetKind(), job.GetName(), job.GetNamespace(), jobName)
	}
	o := job.Object
	if backoff := field(t, name, o, "spec", "backoffLimit"); backoff != float64(0) && backoff != int64(0) {
		t.Errorf("%s: backoffLimit = %v, want 0", name, backoff)
	}
	pod := []string{"spec", "template", "spec"}
	if restart := field(t, name, o, append(pod, "restartPolicy")...); restart != "Never" {
		t.Errorf("%s: restartPolicy = %v, want Never", name, restart)
	}
	if token := field(t, name, o, append(pod, "automountServiceAccountToken")...); token != false {
		t.Errorf("%s: automountServiceAccountToken = %v, want false", name, token)
	}
	if selector := field(t, name, o, append(pod, "nodeSelector", "node.longhorn.io/create-default-disk")...); selector != "true" {
		t.Errorf("%s: nodeSelector node.longhorn.io/create-default-disk = %v, want \"true\"", name, selector)
	}

	claims := map[string]string{} // volume name -> claim
	volumes, _ := field(t, name, o, append(pod, "volumes")...).([]any)
	for _, v := range volumes {
		volume, _ := v.(map[string]any)
		claim, _, _ := unstructured.NestedString(volume, "persistentVolumeClaim", "claimName")
		volumeName, _ := volume["name"].(string)
		claims[volumeName] = claim
	}
	containers, _ := field(t, name, o, append(pod, "containers")...).([]any)
	if len(containers) != 1 {
		t.Fatalf("%s: %d containers, want 1", name, len(containers))
	}
	container, _ := containers[0].(map[string]any)
	if image, _ := container["image"].(string); !strings.Contains(image, "@sha256:") {
		t.Errorf("%s: image %q is not pinned by digest", name, image)
	}
	mounts := map[string]map[string]any{} // mount path -> mount
	list, _ := container["volumeMounts"].([]any)
	for _, m := range list {
		mount, _ := m.(map[string]any)
		path, _ := mount["mountPath"].(string)
		mounts[path] = mount
	}
	for _, want := range []struct {
		path, claim string
		readOnly    bool
	}{{"/src", source, true}, {"/dst", target, false}} {
		mount, ok := mounts[want.path]
		if !ok {
			t.Errorf("%s: no mount at %s", name, want.path)
			continue
		}
		volumeName, _ := mount["name"].(string)
		if claims[volumeName] != want.claim {
			t.Errorf("%s: %s mounts claim %q, want %q", name, want.path, claims[volumeName], want.claim)
		}
		readOnly, _ := mount["readOnly"].(bool)
		if readOnly != want.readOnly {
			t.Errorf("%s: %s readOnly = %v, want %v", name, want.path, readOnly, want.readOnly)
		}
	}
}

func TestTheCopyScriptRejectsAPairOutsideTheThreeOfTheDesign(t *testing.T) {
	stdout, stderr, code := runCopyJob(t, "forgejo-data", "forgejo-data")
	if code != 2 {
		t.Errorf("same volume twice: exit code %d, want 2", code)
	}
	if !strings.Contains(stderr, "usage: copy-job.sh") {
		t.Errorf("same volume twice: stderr %q holds no usage message", stderr)
	}
	if stdout != "" {
		t.Errorf("same volume twice: stdout %q, want empty", stdout)
	}
}

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

// copiedVolumes builds a source and a target as task 3.3 describes them and runs `copy-job.sh --local` on them.
func copiedVolumes(t *testing.T) (src, dst, stdout string, code int) {
	t.Helper()
	root := t.TempDir()
	src, dst = filepath.Join(root, "src"), filepath.Join(root, "dst")
	writeFile(t, filepath.Join(src, "data.db"), "sqlite content")
	if err := os.Link(filepath.Join(src, "data.db"), filepath.Join(src, "data.link")); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(src, "repos", "HEAD"), "ref: refs/heads/main\n")
	if err := os.Mkdir(filepath.Join(src, "lost+found"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(dst, ".before-copy-20260101T000000Z"), 0o755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(dst, "old"), "former content")
	stdout, stderr, code := runCopyJob(t, "--local", src, dst)
	if code != 0 {
		t.Logf("--local: stderr: %s", stderr)
	}
	return src, dst, stdout, code
}

// Scenarios "Copy to the replicated volume" and "Copy back to the hostpath volume".
func TestTheLocalCopyMovesTheFormerTargetAsideAndMatchesTheSource(t *testing.T) {
	_, dst, stdout, code := copiedVolumes(t)
	if code != 0 {
		t.Fatalf("--local: exit code %d, want 0; stdout: %s", code, stdout)
	}
	for _, want := range []string{"target content moved to", "copy verified"} {
		if !strings.Contains(stdout, want) {
			t.Errorf("--local: stdout holds no %q: %s", want, stdout)
		}
	}
	if _, err := os.Lstat(filepath.Join(dst, "old")); !os.IsNotExist(err) {
		t.Errorf("--local: old is still at the root of the target (%v)", err)
	}
	moved, _ := filepath.Glob(filepath.Join(dst, ".before-copy-*", "old"))
	if len(moved) != 1 || strings.Contains(moved[0], "20260101T000000Z") {
		t.Errorf("--local: old under a new .before-copy-* = %v, want one", moved)
	}
	if _, err := os.Stat(filepath.Join(dst, ".before-copy-20260101T000000Z")); err != nil {
		t.Errorf("--local: the earlier .before-copy-20260101T000000Z is no longer at the root of the target: %v", err)
	}
	file, errFile := os.Stat(filepath.Join(dst, "data.db"))
	link, errLink := os.Stat(filepath.Join(dst, "data.link"))
	if errFile != nil || errLink != nil || !os.SameFile(file, link) {
		t.Errorf("--local: data.link is not a hard link to data.db in the target (%v, %v)", errFile, errLink)
	}
	if content, err := os.ReadFile(filepath.Join(dst, "repos", "HEAD")); err != nil || string(content) != "ref: refs/heads/main\n" {
		t.Errorf("--local: repos/HEAD in the target = %q (%v)", content, err)
	}
	if _, err := os.Lstat(filepath.Join(dst, "lost+found")); !os.IsNotExist(err) {
		t.Errorf("--local: the target has a lost+found (%v)", err)
	}
}

// Scenario "Copy differs".
func TestTheVerificationFailsWhenTheCopyDiffersAndLeavesTheSourceUnchanged(t *testing.T) {
	src, dst, stdout, code := copiedVolumes(t)
	if code != 0 {
		t.Fatalf("copy differs: --local exit code %d, want 0; stdout: %s", code, stdout)
	}
	// Same length as "sqlite content": only the content differs.
	if err := os.WriteFile(filepath.Join(dst, "data.db"), []byte("SQLITE CONTENT"), 0o644); err != nil {
		t.Fatal(err)
	}
	stdout, stderr, code := runCopyJob(t, "--verify", src, dst)
	if code != 1 {
		t.Errorf("copy differs: --verify exit code %d, want 1; stderr: %s", code, stderr)
	}
	if !strings.Contains(stdout, "copy differs:") {
		t.Errorf("copy differs: stdout holds no %q: %s", "copy differs:", stdout)
	}
	if content, err := os.ReadFile(filepath.Join(src, "data.db")); err != nil || string(content) != "sqlite content" {
		t.Errorf("copy differs: source data.db = %q (%v), want unchanged", content, err)
	}
}
