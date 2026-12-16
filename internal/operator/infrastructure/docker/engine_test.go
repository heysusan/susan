package docker_test

import (
	"archive/tar"
	"encoding/binary"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// container is what the fake engine knows of a container.
type container struct {
	Config  map[string]any
	Files   map[string]string // files put by the archive, by path, with their content
	Running bool
	Exited  bool
	Code    int
	Logs    string // what the container wrote on stderr
	Health  string // the state of its healthcheck once started: healthy unless set
}

// fakeEngine serves the part of the Docker API the executor uses, on a Unix socket.
type fakeEngine struct {
	mu         sync.Mutex
	socket     string
	containers map[string]*container
	calls      []string
	refuse     string                          // an action the engine answers with 500
	runtimes   []string                        // the runtimes /info declares
	images     []string                        // the images the engine holds
	builds     []string                        // the query of each build, then the files of its context
	onCreate   func(name string, c *container) // changes a container as it is created, under the lock
	execs      map[string][]string             // the command of each exec, by id
	volumes    map[string]map[string]string    // name -> labels
	networks   map[string]map[string]string    // name -> labels
}

func newEngine(t *testing.T) *fakeEngine {
	t.Helper()
	e := &fakeEngine{socket: filepath.Join(t.TempDir(), "docker.sock"), containers: map[string]*container{}, volumes: map[string]map[string]string{}, networks: map[string]map[string]string{}}
	listener, err := net.Listen("unix", e.socket)
	if err != nil {
		t.Fatal(err)
	}
	server := &http.Server{Handler: http.HandlerFunc(e.serve), ReadHeaderTimeout: 5e9}
	go func() { _ = server.Serve(listener) }()
	t.Cleanup(func() { _ = server.Close() })
	return e
}

func (e *fakeEngine) serve(w http.ResponseWriter, r *http.Request) {
	e.mu.Lock()
	defer e.mu.Unlock()
	path, ok := strings.CutPrefix(r.URL.Path, "/v1.45")
	if !ok {
		http.Error(w, `{"message":"unknown version"}`, http.StatusBadRequest)
		return
	}
	e.calls = append(e.calls, r.Method+" "+path+"?"+r.URL.RawQuery)
	if path == "/info" {
		runtimes := map[string]any{}
		for _, name := range e.runtimes {
			runtimes[name] = map[string]string{"path": name}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"Runtimes": runtimes})
		return
	}
	if ref, ok := strings.CutPrefix(path, "/images/"); ok {
		ref = strings.TrimSuffix(ref, "/json")
		if e.refuse == "images" {
			http.Error(w, `{"message":"refused by the fake engine"}`, http.StatusInternalServerError)
			return
		}
		for _, held := range e.images {
			if held == ref {
				_ = json.NewEncoder(w).Encode(map[string]any{"Id": "sha256:1"})
				return
			}
		}
		http.Error(w, `{"message":"No such image: `+ref+`"}`, http.StatusNotFound)
		return
	}
	if path == "/containers/json" || path == "/volumes" || path == "/networks" {
		var filters struct{ Label []string }
		_ = json.Unmarshal([]byte(r.URL.Query().Get("filters")), &filters)
		match := func(labels map[string]string) bool {
			for _, f := range filters.Label {
				k, v, hasValue := strings.Cut(f, "=")
				if got, ok := labels[k]; !ok || hasValue && got != v {
					return false
				}
			}
			return true
		}
		var out []map[string]any
		switch path {
		case "/containers/json":
			for name, c := range e.containers {
				labels := map[string]string{}
				if raw, ok := c.Config["Labels"].(map[string]any); ok {
					for k, v := range raw {
						labels[k], _ = v.(string)
					}
				}
				if match(labels) {
					out = append(out, map[string]any{"Id": name, "Names": []string{"/" + name}, "Labels": labels})
				}
			}
		case "/volumes":
			for name, labels := range e.volumes {
				if match(labels) {
					out = append(out, map[string]any{"Name": name, "Labels": labels})
				}
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"Volumes": out})
			return
		case "/networks":
			for name, labels := range e.networks {
				if match(labels) {
					out = append(out, map[string]any{"Name": name, "Labels": labels})
				}
			}
		}
		_ = json.NewEncoder(w).Encode(out)
		return
	}
	if r.Method == http.MethodDelete && (strings.HasPrefix(path, "/volumes/") || strings.HasPrefix(path, "/networks/")) {
		kind, name, _ := strings.Cut(strings.TrimPrefix(path, "/"), "/")
		objects := map[string]map[string]map[string]string{"volumes": e.volumes, "networks": e.networks}[kind]
		if _, ok := objects[name]; !ok {
			http.Error(w, `{"message":"no such object"}`, http.StatusNotFound)
			return
		}
		delete(objects, name)
		w.WriteHeader(http.StatusNoContent)
		return
	}
	if path == "/volumes/create" || path == "/networks/create" {
		var body struct {
			Name   string
			Labels map[string]string
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		if path == "/volumes/create" {
			e.volumes[body.Name] = body.Labels
		} else {
			if _, ok := e.networks[body.Name]; ok {
				http.Error(w, `{"message":"network with name `+body.Name+` already exists"}`, http.StatusConflict)
				return
			}
			e.networks[body.Name] = body.Labels
		}
		w.WriteHeader(http.StatusCreated)
		_, _ = io.WriteString(w, `{"Id":"`+body.Name+`","Name":"`+body.Name+`"}`)
		return
	}
	if name, ok := strings.CutSuffix(strings.TrimPrefix(path, "/containers/"), "/exec"); ok && r.Method == http.MethodPost && strings.HasPrefix(path, "/containers/") {
		var body struct{ Cmd []string }
		_ = json.NewDecoder(r.Body).Decode(&body)
		if e.containers[name] == nil {
			http.Error(w, `{"message":"No such container"}`, http.StatusNotFound)
			return
		}
		if e.execs == nil {
			e.execs = map[string][]string{}
		}
		id := "exec-" + strconv.Itoa(len(e.execs))
		e.execs[id] = body.Cmd
		w.WriteHeader(http.StatusCreated)
		_, _ = io.WriteString(w, `{"Id":"`+id+`"}`)
		return
	}
	if id, ok := strings.CutSuffix(strings.TrimPrefix(path, "/exec/"), "/start"); ok && strings.HasPrefix(path, "/exec/") {
		// The stream of an exec without a terminal, on the connection taken over: the program says its command on its
		// output, echoes its input, and writes a line on its error stream.
		_, _ = io.Copy(io.Discard, r.Body)
		conn, rw, err := w.(http.Hijacker).Hijack()
		if err != nil {
			return
		}
		cmd := e.execs[id]
		e.mu.Unlock()
		defer e.mu.Lock()
		defer conn.Close() //nolint:errcheck // the exec is over
		_, _ = rw.WriteString("HTTP/1.1 101 UPGRADED\r\nContent-Type: application/vnd.docker.raw-stream\r\nConnection: Upgrade\r\nUpgrade: tcp\r\n\r\n")
		frame := func(kind byte, text string) {
			header := make([]byte, 8)
			header[0] = kind
			binary.BigEndian.PutUint32(header[4:], uint32(len(text)))
			_, _ = rw.Write(append(header, text...))
		}
		frame(1, strings.Join(cmd, " ")+"\n")
		_ = rw.Flush()
		input, _ := io.ReadAll(rw)
		frame(1, string(input))
		frame(2, "done\n")
		_ = rw.Flush()
		return
	}
	if id, ok := strings.CutSuffix(strings.TrimPrefix(path, "/exec/"), "/json"); ok && strings.HasPrefix(path, "/exec/") {
		_ = json.NewEncoder(w).Encode(map[string]any{"ID": id, "Running": false, "ExitCode": 3})
		return
	}
	if path == "/build" {
		names := []string{}
		reader := tar.NewReader(r.Body)
		for {
			header, err := reader.Next()
			if err != nil {
				break
			}
			names = append(names, header.Name)
		}
		e.builds = append(e.builds, r.URL.RawQuery+" "+strings.Join(names, ","))
		if strings.Contains(r.URL.Query().Get("dockerfile"), "broken") {
			_, _ = io.WriteString(w, `{"stream":"Step 2/2 : RUN false\n"}`+"\n"+`{"error":"The command '/bin/sh -c false' returned a non-zero code: 1","errorDetail":{"message":"The command '/bin/sh -c false' returned a non-zero code: 1"}}`+"\n")
			return
		}
		_, _ = io.WriteString(w, `{"stream":"Step 1/1 : FROM busybox\n"}`+"\n"+`{"aux":{"ID":"sha256:built"}}`+"\n")
		return
	}
	parts := strings.Split(strings.TrimPrefix(path, "/containers/"), "/")
	if path == "/containers/create" {
		name := r.URL.Query().Get("name")
		if e.containers[name] != nil {
			http.Error(w, `{"message":"Conflict. The container name is already in use"}`, http.StatusConflict)
			return
		}
		c := &container{Files: map[string]string{}}
		_ = json.NewDecoder(r.Body).Decode(&c.Config)
		if e.onCreate != nil {
			e.onCreate(name, c)
		}
		e.containers[name] = c
		w.WriteHeader(http.StatusCreated)
		_, _ = io.WriteString(w, `{"Id":"`+name+`"}`)
		return
	}
	c := e.containers[parts[0]]
	if c == nil {
		http.Error(w, `{"message":"No such container"}`, http.StatusNotFound)
		return
	}
	action := ""
	if len(parts) > 1 {
		action = parts[1]
	}
	if action != "" && action == e.refuse {
		http.Error(w, `{"message":"refused by the fake engine"}`, http.StatusInternalServerError)
		return
	}
	switch {
	case r.Method == http.MethodPost && action == "wait":
		// The engine answers once the container is not running: the lock is let go while it waits.
		for c.Running {
			e.mu.Unlock()
			select {
			case <-r.Context().Done():
				e.mu.Lock()
				return
			case <-time.After(5 * time.Millisecond):
			}
			e.mu.Lock()
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"StatusCode": c.Code})
	case r.Method == http.MethodPost && action == "kill":
		if !c.Running {
			http.Error(w, `{"message":"container is not running"}`, http.StatusConflict)
			return
		}
		c.Running, c.Exited, c.Code = false, true, 143
		w.WriteHeader(http.StatusNoContent)
	case r.Method == http.MethodGet && action == "logs":
		// The stream of a container without a terminal: a header of 8 bytes (2 for stderr, then the size) before each frame.
		frame := make([]byte, 8, 8+len(c.Logs))
		frame[0] = 2
		binary.BigEndian.PutUint32(frame[4:], uint32(len(c.Logs)))
		_, _ = w.Write(append(frame, c.Logs...))
	case r.Method == http.MethodGet && action == "archive":
		base := filepath.Base(r.URL.Query().Get("path"))
		tw := tar.NewWriter(w)
		if content, isFile := c.Files[r.URL.Query().Get("path")]; isFile {
			// A file the container holds, alone under its base name, as the engine gives it.
			_ = tw.WriteHeader(&tar.Header{Typeflag: tar.TypeReg, Name: base, Mode: 0o644, Size: int64(len(content))})
			_, _ = io.WriteString(tw, content)
			_ = tw.Close()
			return
		}
		// The folder asked, with a Dockerfile, under its base name, as the engine gives it.
		_ = tw.WriteHeader(&tar.Header{Typeflag: tar.TypeDir, Name: base + "/", Mode: 0o755})
		_ = tw.WriteHeader(&tar.Header{Typeflag: tar.TypeReg, Name: base + "/Dockerfile", Mode: 0o644, Size: 13})
		_, _ = io.WriteString(tw, "FROM busybox\n")
		_ = tw.Close()
	case r.Method == http.MethodHead && action == "archive":
		if _, ok := c.Files[r.URL.Query().Get("path")]; !ok {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		w.WriteHeader(http.StatusOK)
	case r.Method == http.MethodPut && action == "archive":
		reader := tar.NewReader(r.Body)
		for {
			header, err := reader.Next()
			if err != nil {
				break
			}
			content, _ := io.ReadAll(reader)
			if header.Typeflag == tar.TypeReg {
				c.Files[r.URL.Query().Get("path")+"/"+header.Name] = string(content)
			}
		}
		w.WriteHeader(http.StatusOK)
	case action == "start":
		if c.Running {
			w.WriteHeader(http.StatusNotModified)
			return
		}
		c.Running = true
		w.WriteHeader(http.StatusNoContent)
	case action == "stop":
		if !c.Running {
			w.WriteHeader(http.StatusNotModified)
			return
		}
		c.Running, c.Exited, c.Code = false, true, 143
		w.WriteHeader(http.StatusNoContent)
	case r.Method == http.MethodDelete && action == "":
		delete(e.containers, parts[0])
		w.WriteHeader(http.StatusNoContent)
	case r.Method == http.MethodGet && action == "json":
		status := "created"
		switch {
		case c.Running:
			status = "running"
		case c.Exited:
			status = "exited"
		}
		state := map[string]any{"Status": status, "Running": c.Running, "ExitCode": c.Code}
		if _, probed := c.Config["Healthcheck"]; probed && (c.Running || c.Exited) {
			health := c.Health
			if health == "" {
				health = "healthy"
			}
			state["Health"] = map[string]any{"Status": health}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"State": state, "Config": c.Config, "HostConfig": c.Config["HostConfig"]})
	default:
		http.Error(w, `{"message":"not served by the fake engine"}`, http.StatusNotImplemented)
	}
}

func (e *fakeEngine) container(name string) *container {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.containers[name]
}

func (e *fakeEngine) exit(name string, code int) {
	e.mu.Lock()
	defer e.mu.Unlock()
	c := e.containers[name]
	c.Running, c.Exited, c.Code = false, true, code
}

func (e *fakeEngine) set(name string, change func(*container)) {
	e.mu.Lock()
	defer e.mu.Unlock()
	change(e.containers[name])
}

func (e *fakeEngine) volume(name string) map[string]string {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.volumes[name]
}

func (e *fakeEngine) seen() []string {
	e.mu.Lock()
	defer e.mu.Unlock()
	return append([]string(nil), e.calls...)
}
