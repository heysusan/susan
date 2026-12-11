package forgejo

import (
	"cmp"
	"context"
	"errors"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Commit returns the identifier of the head commit of a branch. found is false for a branch or a repository the forge does not
// know, or that the token cannot see.
func (f *Forge) Commit(ctx context.Context, repository, branch string) (sha string, found bool, err error) {
	var b struct {
		Commit struct {
			ID string `json:"id"`
		} `json:"commit"`
	}
	if err := f.get(ctx, "/repos/"+repository+"/branches/"+url.PathEscape(branch), nil, &b); err != nil {
		var status *StatusError
		if errors.As(err, &status) && status.Status == http.StatusNotFound {
			return "", false, nil
		}
		return "", false, err
	}
	return b.Commit.ID, b.Commit.ID != "", nil
}

// File returns the content of a file of the repository at a commit, a branch or a tag. found is false when the file does not
// exist there. A file larger than maxFile bytes is an error: the files read here are configuration.
func (f *Forge) File(ctx context.Context, repository, ref, path string) (content []byte, found bool, err error) {
	query := url.Values{"ref": {ref}}
	u := strings.TrimRight(f.BaseURL, "/") + "/api/v1/repos/" + repository + "/raw/" + escapePath(path) + "?" + query.Encode()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, false, &RequestError{Op: "build the request", Err: err}
	}
	if f.Token != "" {
		req.Header.Set("Authorization", "token "+f.Token)
	}
	client := f.Client
	if client == nil {
		client = &http.Client{Timeout: 10 * time.Second}
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, false, &RequestError{Op: "call the forge", Err: err}
	}
	defer resp.Body.Close()
	switch {
	case resp.StatusCode == http.StatusNotFound:
		return nil, false, nil
	case resp.StatusCode/100 != 2:
		return nil, false, &StatusError{Status: resp.StatusCode}
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxFile+1))
	if err != nil {
		return nil, false, &RequestError{Op: "read the file", Err: err}
	}
	if len(raw) > maxFile {
		return nil, false, &FileTooLargeError{Path: path}
	}
	return raw, true, nil
}

// maxFile bounds a file read from the repository; the files of a stack are limited to 1 MiB together by the operator.
const maxFile = 1 << 20

// CloneURL is the address a pod clones the repository from.
func (f *Forge) CloneURL(repository string) string {
	return strings.TrimRight(f.BaseURL, "/") + "/" + repository + ".git"
}

// Entries returns the names of the entries of a directory of the repository at a ref. found is false when the ref or the
// directory does not exist there. It walks the git trees from the ref, one call per segment of dir: the contents API listed
// a large folder (openspec/changes/archive) in several seconds, since it reads the last commit of each entry.
func (f *Forge) Entries(ctx context.Context, repository, ref, dir string) (names []string, found bool, err error) {
	tree := ref
	for _, segment := range strings.Split(strings.Trim(dir, "/"), "/") {
		entries, found, err := f.treeEntries(ctx, repository, tree)
		if err != nil || !found {
			return nil, false, err
		}
		next := ""
		for _, e := range entries {
			if e.Path == segment && e.Type == "tree" {
				next = e.SHA
				break
			}
		}
		if next == "" {
			return nil, false, nil
		}
		tree = next
	}
	entries, found, err := f.treeEntries(ctx, repository, tree)
	if err != nil || !found {
		return nil, false, err
	}
	names = make([]string, len(entries))
	for i, e := range entries {
		names[i] = e.Path
	}
	return names, true, nil
}

type treeEntry struct {
	Path string `json:"path"`
	Type string `json:"type"`
	SHA  string `json:"sha"`
}

// treeEntries reads the entries of one git tree, a commit or a branch standing for its root tree, page after page while
// the forge says the list is truncated. found is false when the forge does not know the tree.
func (f *Forge) treeEntries(ctx context.Context, repository, sha string) (entries []treeEntry, found bool, err error) {
	for page := 1; ; page++ {
		var answer struct {
			Tree      []treeEntry `json:"tree"`
			Truncated bool        `json:"truncated"`
		}
		query := url.Values{"page": {strconv.Itoa(page)}}
		if err := f.get(ctx, "/repos/"+repository+"/git/trees/"+url.PathEscape(sha), query, &answer); err != nil {
			var status *StatusError
			if errors.As(err, &status) && status.Status == http.StatusNotFound {
				return nil, false, nil
			}
			return nil, false, err
		}
		entries = append(entries, answer.Tree...)
		if !answer.Truncated || len(answer.Tree) == 0 {
			return entries, true, nil
		}
	}
}

// Tree returns the path in the repository of every file under a directory at a ref, through the contents of each
// subdirectory. Symbolic links and submodules are left out. found is false when the directory does not exist there. A tree
// of more than maxTree files is an error: the directories read here are the folder of a change.
func (f *Forge) Tree(ctx context.Context, repository, ref, dir string) (paths []string, found bool, err error) {
	pending := []string{dir}
	for len(pending) > 0 {
		current := pending[0]
		pending = pending[1:]
		var entries []struct {
			Name string `json:"name"`
			Path string `json:"path"`
			Type string `json:"type"`
		}
		if err := f.get(ctx, "/repos/"+repository+"/contents/"+escapePath(current), url.Values{"ref": {ref}}, &entries); err != nil {
			var status *StatusError
			if current == dir && errors.As(err, &status) && status.Status == http.StatusNotFound {
				return nil, false, nil
			}
			return nil, false, err
		}
		for _, e := range entries {
			path := e.Path
			if path == "" {
				path = current + "/" + e.Name
			}
			switch e.Type {
			case "file":
				paths = append(paths, path)
			case "dir":
				pending = append(pending, path)
			}
		}
		if len(paths)+len(pending) > maxTree {
			return nil, false, &TreeTooLargeError{Dir: dir}
		}
	}
	sort.Strings(paths)
	return paths, true, nil
}

// maxTree bounds the files of a tree.
const maxTree = 500

// BranchURL is the web address of a branch of the repository, on the public address of the forge.
func (f *Forge) BranchURL(repository, branch string) string {
	return strings.TrimRight(cmp.Or(f.PublicURL, f.BaseURL), "/") + "/" + repository + "/src/branch/" + escapePath(branch)
}

func escapePath(p string) string {
	parts := strings.Split(p, "/")
	for i, s := range parts {
		parts[i] = url.PathEscape(s)
	}
	return strings.Join(parts, "/")
}
