// Package factoryruntime reads the `runtime` section of .awf/factory.json and the files it lists. It is a shared contract with no
// layer: the dashboard reads the files from the forge, susan from the local folder, through the same callback.
package factoryruntime

import (
	"encoding/json"
	"path"
)

// Stack is the runtime section of .awf/factory.json with the content of the files it lists, indexed by the name as listed.
type Stack struct {
	Compose, Include, Profiles, AllowRoot []string
	Files                                 map[string]string
	Image                                 string
}

// Problem names what is wrong with the runtime section.
type Problem string

const (
	InvalidJSON       Problem = "invalid-json"
	NoRuntime         Problem = "no-runtime"
	ImageWithoutFiles Problem = "image-without-files"
	MissingFile       Problem = "missing-file"
)

// Error is a runtime section that cannot be read; File names the listed file for MissingFile, Err the cause for InvalidJSON.
type Error struct {
	Problem Problem
	File    string
	Err     error
}

func (*Error) Error() string   { return "The runtime section of .awf/factory.json cannot be read." }
func (e *Error) Unwrap() error { return e.Err }

// Read decodes factory and reads, through file, each file that runtime.files and runtime.include list.
func Read(factory []byte, file func(name string) (content []byte, found bool, err error)) (Stack, error) {
	var doc struct {
		Runtime *struct {
			Files     []string `json:"files"`
			Include   []string `json:"include"`
			Profiles  []string `json:"profiles"`
			AllowRoot []string `json:"allow_root"`
			Image     string   `json:"image"`
		} `json:"runtime"`
	}
	if err := json.Unmarshal(factory, &doc); err != nil {
		return Stack{}, &Error{Problem: InvalidJSON, Err: err}
	}
	r := doc.Runtime
	if r == nil {
		return Stack{}, &Error{Problem: NoRuntime}
	}
	stack := Stack{Compose: r.Files, Include: r.Include, Profiles: r.Profiles, AllowRoot: r.AllowRoot, Image: r.Image}
	if len(r.Files) == 0 {
		if r.Image != "" {
			return Stack{}, &Error{Problem: ImageWithoutFiles}
		}
		return stack, nil
	}
	stack.Files = map[string]string{}
	read := map[string]bool{}
	for _, name := range append(append([]string{}, r.Files...), r.Include...) {
		clean := path.Clean(name)
		if read[clean] {
			continue
		}
		read[clean] = true
		content, found, err := file(clean)
		if err != nil {
			return Stack{}, err
		}
		if !found {
			return Stack{}, &Error{Problem: MissingFile, File: name}
		}
		stack.Files[name] = string(content)
	}
	return stack, nil
}
