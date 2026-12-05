package main

import (
	"fmt"
	"os"
	"time"
)

// orphanCheckInterval keeps the plugin well under the five seconds that follow the death of awf.
const orphanCheckInterval = time.Second

// watchParent calls onOrphan once the parent process changes: when awf dies by SIGKILL the plugin is adopted by another
// process and would go on running (finding 53). The returned function stops the watch.
func watchParent(interval time.Duration, getppid func() int, onOrphan func()) (stop func()) {
	parent := getppid()
	done := make(chan struct{})
	go func() {
		t := time.NewTicker(interval)
		defer t.Stop()
		for {
			select {
			case <-done:
				return
			case <-t.C:
				if getppid() != parent {
					onOrphan()
					return
				}
			}
		}
	}()
	return func() { close(done) }
}

func exitOrphaned() {
	fmt.Fprintln(os.Stderr, "nexus-plugin: awf is gone, stopping")
	os.Exit(0)
}
