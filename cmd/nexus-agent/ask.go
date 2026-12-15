package main

import (
	"encoding/json"
	"fmt"
	"io"
	"strings"
)

// askRequest is the awf_request object that the ask command prints (design D3).
type askRequest struct {
	Kind        string   `json:"kind"`
	Question    string   `json:"question"`
	Options     []string `json:"options"`
	Recommended string   `json:"recommended"`
	ResumeStep  string   `json:"resume_step"`
	Input       string   `json:"input"`
}

// askCommand is the ask command of pack openspec-tdd (design D3). It prints the request line of its options on stdout
// and always returns 0: contract 3 ignores the exit code, so a failure would leave the run waiting with no request.
func askCommand(args []string, stdout, stderr io.Writer) int {
	r := askRequest{Kind: "decision", Options: []string{}}
	for i := 0; i < len(args); i++ {
		name := args[i]
		if !strings.HasPrefix(name, "--") {
			continue
		}
		value := ""
		if i+1 < len(args) {
			i++
			value = args[i]
		}
		switch name {
		case "--run": // ponytail: the run is the one of the pod
		case "--kind":
			r.Kind = value
		case "--question":
			r.Question = value
		case "--options":
			r.Options = strings.Split(value, ",")
		case "--recommended":
			r.Recommended = value
		case "--resume-step":
			r.ResumeStep = value
		case "--input":
			r.Input = value
		default:
			fmt.Fprintf(stderr, "unknown option %s, ignored\n", name)
		}
	}
	if r.Question == "" {
		fmt.Fprintln(stderr, "missing option --question")
	}
	if r.ResumeStep == "" {
		fmt.Fprintln(stderr, "missing option --resume-step")
	}
	line, _ := json.Marshal(map[string]askRequest{"awf_request": r}) // a struct of strings always encodes
	fmt.Fprintf(stdout, "%s\n", line)
	return 0
}
