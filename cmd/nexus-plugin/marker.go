package main

import (
	"fmt"
	"os"
	"strconv"
)

// writeMarker leaves a file that proves the plugin started: AWF lists a plugin as loaded even when its process cannot start
// (unwritable TMPDIR, broken binary), so nexus-agent looks for this file instead. An empty path means no marker is wanted.
func writeMarker(path string) {
	if path == "" {
		return
	}
	if err := os.WriteFile(path, []byte(strconv.Itoa(os.Getpid())+"\n"), 0o600); err != nil {
		fmt.Fprintln(os.Stderr, "nexus-plugin: marker not written:", err)
	}
}
