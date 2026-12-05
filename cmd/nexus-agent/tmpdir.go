package main

import (
	"os"
	"path/filepath"
)

// ensureTempDir creates the directory that TMPDIR names. The image points TMPDIR into the volume of the run, and a volume
// mounted over /state hides what the image put there: without the directory the dashboard plugin cannot create its socket and
// does not start, while awf goes on without it (finding 55). An empty TMPDIR asks nothing.
func ensureTempDir(getenv func(string) string) error {
	dir := getenv("TMPDIR")
	if dir == "" {
		return nil
	}
	return os.MkdirAll(dir, 0o700)
}

// linkPacks makes the workflow packs of the image appear in $XDG_DATA_HOME/awf/workflow-packs, the global folder where
// `awf run <pack>/<workflow>` looks for them. The image installs them read-only in NEXUS_AGENT_PACKS_DIR; the volume of the
// run, mounted over XDG_DATA_HOME, would hide a copy made in the image. A folder that already exists is left as it is: a
// project or a resumed run may have its own. An empty NEXUS_AGENT_PACKS_DIR links nothing.
func linkPacks(getenv func(string) string) error {
	packs, data := getenv("NEXUS_AGENT_PACKS_DIR"), getenv("XDG_DATA_HOME")
	if packs == "" || data == "" {
		return nil
	}
	link := filepath.Join(data, "awf", "workflow-packs")
	if _, err := os.Lstat(link); err == nil {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(link), 0o700); err != nil {
		return err
	}
	return os.Symlink(packs, link)
}
