package main

import (
	"regexp"
	"testing"
)

// A run id is the name of a WorkflowRun, of a Job ("nexus-run-" + id) and of two Secrets: a DNS label of 63 characters at most.
var dnsLabel = regexp.MustCompile(`^[a-z0-9]([-a-z0-9]*[a-z0-9])?$`)

func TestRunIdentifiersAreDNSLabelsAndDoNotRepeat(t *testing.T) {
	seen := map[string]bool{}
	for range 1000 {
		id := string(randomIDs{}.New())

		if !dnsLabel.MatchString("nexus-inputs-"+id) || len("nexus-inputs-"+id) > 63 || seen[id] {
			t.Fatalf("got %q (seen before: %v)", id, seen[id])
		}
		seen[id] = true
	}
}
