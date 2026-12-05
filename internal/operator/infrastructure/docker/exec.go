package docker

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"path"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/gplanchat/susan/internal/operator/domain"
	"github.com/gplanchat/susan/internal/podexec"
)

// serviceName is the form Compose allows for the name of a service.
var serviceName = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.-]*$`)

// TokenVerifier checks the token a run presents.
type TokenVerifier interface {
	Valid(run domain.RunID, presented string) bool
}

// ExecRelay runs the commands of nexus-exec in the services of the runs: the agent has no right on the Docker engine, the
// operator admits each command with the rule of the admission policy of the cluster (podexec.Admit) against the label
// nexus.exec of the service, then relays the streams of a docker exec and its exit code. It is a boundary: what fails is
// answered to nexus-exec, and logged.
type ExecRelay struct {
	e      *Executor
	tokens TokenVerifier
}

func NewExecRelay(e *Executor, tokens TokenVerifier) *ExecRelay {
	return &ExecRelay{e: e, tokens: tokens}
}

func (x *ExecRelay) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost || r.URL.Path != podexec.ExecPath {
		http.Error(w, "unknown path", http.StatusNotFound)
		return
	}
	run := domain.RunID(r.Header.Get("X-Nexus-Run"))
	token, _ := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	if run == "" || !x.tokens.Valid(run, token) {
		http.Error(w, "the token is not the one of the run", http.StatusUnauthorized)
		return
	}
	var req podexec.ExecRequest
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&req); err != nil {
		http.Error(w, "the request is not valid JSON", http.StatusBadRequest)
		return
	}
	if !serviceName.MatchString(req.Service) {
		// The name goes into a path of the API of the engine: only the names Compose allows reach it.
		http.Error(w, "the run has no service "+strconv.Quote(req.Service), http.StatusNotFound)
		return
	}
	service, found, err := x.service(r.Context(), run, req.Service)
	switch {
	case err != nil:
		x.e.cfg.Log.Warn("the service of a run could not be read for nexus-exec", "run", run, "service", req.Service, "cause", err)
		http.Error(w, "the operator could not read the service "+req.Service+" of the run; its log gives the detail", http.StatusBadGateway)
		return
	case !found:
		http.Error(w, "the run has no service "+req.Service+" (or it is not started yet)", http.StatusNotFound)
		return
	}
	var programs []string
	if list := service.Config.Labels[execLabel]; list != "" {
		programs = strings.Split(list, ",")
	}
	if err := podexec.Admit(req.Command, programs); err != nil {
		program := err.(*podexec.NotAdmittedError).Program
		http.Error(w, ""+program+" is not declared for the service "+req.Service+" (label nexus.exec of its service)", http.StatusForbidden)
		return
	}
	command := append([]string(nil), req.Command...)
	if command[3] == "nexus-exec" {
		command[4] = service.folder(command[4], StateVolume(run))
	}
	x.relay(w, run, ServiceName(run, req.Service), command, req.Stdin)
}

// inspectedService is what the relay reads of the container of a service.
type inspectedService struct {
	Config struct {
		Labels     map[string]string
		WorkingDir string
	}
	HostConfig struct {
		Mounts []struct {
			Source, Target string
			VolumeOptions  struct{ Subpath string }
		}
	}
}

func (x *ExecRelay) service(ctx context.Context, run domain.RunID, name string) (inspectedService, bool, error) {
	var out inspectedService
	status, body, err := x.e.call(ctx, "inspect", http.MethodGet, "/containers/"+ServiceName(run, name)+"/json", nil, "", nil)
	switch {
	case err != nil:
		return out, false, err
	case status == http.StatusNotFound:
		return out, false, nil
	case status != http.StatusOK:
		return out, false, unexpected("inspect", status, body)
	}
	if err := json.Unmarshal(body, &out); err != nil {
		return out, false, &EngineError{Op: "inspect", Status: status, Err: err}
	}
	if out.Config.Labels[runLabel] != string(run) || out.Config.Labels[serviceLabel] != name {
		return out, false, nil
	}
	return out, true, nil
}

// folder turns a folder of the agent (under the clone, /state/work) into the folder of the service that mounts it, the
// deepest mount first; a folder no mount holds becomes the working directory of the service, or /.
func (s inspectedService) folder(dir, state string) string {
	best, out := -1, ""
	if rel, ok := strings.CutPrefix(path.Clean(dir), workDir); ok && (rel == "" || strings.HasPrefix(rel, "/")) {
		for _, m := range s.HostConfig.Mounts {
			sub, isClone := strings.CutPrefix(m.VolumeOptions.Subpath, "work")
			if m.Source != state || !isClone || (sub != "" && !strings.HasPrefix(sub, "/")) {
				continue
			}
			if rest, ok := strings.CutPrefix(rel, sub); ok && (rest == "" || strings.HasPrefix(rest, "/")) && len(sub) > best {
				best, out = len(sub), path.Join(m.Target, rest)
			}
		}
	}
	if best >= 0 {
		return out
	}
	if s.Config.WorkingDir != "" {
		return s.Config.WorkingDir
	}
	return "/"
}

// relay creates the exec, takes over both connections, and copies: the frames of input of nexus-exec to the exec, the
// multiplexed stream of the exec (already in the layout of the frames of nexus-exec) back, then the exit code.
func (x *ExecRelay) relay(w http.ResponseWriter, run domain.RunID, container string, command []string, stdin bool) {
	ctx := context.Background() // the exec outlives the request: it ends with the program
	log := x.e.cfg.Log.With("run", run, "container", container)
	body, _ := json.Marshal(map[string]any{"AttachStdin": stdin, "AttachStdout": true, "AttachStderr": true, "Cmd": command}) // plain values
	status, answer, err := x.e.call(ctx, "exec", http.MethodPost, "/containers/"+container+"/exec", nil, "application/json", bytes.NewReader(body))
	if err == nil && status != http.StatusCreated {
		err = unexpected("exec", status, answer)
	}
	var created struct {
		ID string `json:"Id"`
	}
	if err == nil {
		err = json.Unmarshal(answer, &created)
	}
	if err != nil {
		log.Warn("nexus-exec could not create the exec", "cause", err)
		http.Error(w, "the operator could not run the command in "+container+"; its log gives the detail", http.StatusBadGateway)
		return
	}
	engine, stream, err := x.e.attach(ctx, created.ID)
	if err != nil {
		log.Warn("nexus-exec could not start the exec", "cause", err)
		http.Error(w, "the operator could not run the command in "+container+"; its log gives the detail", http.StatusBadGateway)
		return
	}
	defer engine.Close() //nolint:errcheck // the exec is over
	client, rw, err := http.NewResponseController(w).Hijack()
	if err != nil {
		log.Warn("nexus-exec could not take over its connection", "cause", err)
		return
	}
	defer client.Close() //nolint:errcheck // the exec is over
	if _, err := rw.WriteString("HTTP/1.1 101 Switching Protocols\r\nConnection: Upgrade\r\nUpgrade: nexus-exec\r\n\r\n"); err != nil {
		return
	}
	if err := rw.Flush(); err != nil {
		return
	}
	go forwardInput(rw.Reader, engine)
	if _, err := io.Copy(client, stream); err != nil {
		log.Info("nexus-exec stopped relaying the output of a command", "cause", err)
		return
	}
	code, err := x.e.execCode(ctx, created.ID)
	if err != nil {
		log.Warn("nexus-exec could not read the exit code of a command", "cause", err)
		return // nexus-exec reports a stream without exit code
	}
	_ = podexec.WriteFrame(client, podexec.FrameExit, []byte(strconv.Itoa(code))) // a client gone has nothing to read
}

// forwardInput writes the input frames of nexus-exec to the exec, and closes its input at the empty frame or at the end of
// the connection.
func forwardInput(from io.Reader, to net.Conn) {
	defer func() {
		if half, ok := to.(interface{ CloseWrite() error }); ok {
			_ = half.CloseWrite() // the exec may be over already
		}
	}()
	for {
		kind, payload, err := podexec.ReadFrame(from)
		if err != nil || kind != podexec.FrameStdin || len(payload) == 0 {
			return
		}
		if _, err := to.Write(payload); err != nil {
			return
		}
	}
}

// attach starts an exec on a connection of its own to the engine, taken over (Upgrade: tcp), and returns it with a reader
// of the stream, which may hold bytes the answer read ahead.
func (e *Executor) attach(ctx context.Context, id string) (net.Conn, io.Reader, error) {
	conn, err := (&net.Dialer{}).DialContext(ctx, "unix", e.cfg.Socket)
	if err != nil {
		return nil, nil, &EngineError{Op: "exec-start", Err: err}
	}
	req, err := http.NewRequest(http.MethodPost, "http://docker/"+apiVersion+"/exec/"+id+"/start", strings.NewReader(`{"Detach":false,"Tty":false}`))
	if err != nil {
		_ = conn.Close()
		return nil, nil, &EngineError{Op: "exec-start", Err: err}
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Connection", "Upgrade")
	req.Header.Set("Upgrade", "tcp")
	if err := req.Write(conn); err != nil {
		_ = conn.Close()
		return nil, nil, &EngineError{Op: "exec-start", Err: err}
	}
	r := bufio.NewReader(conn)
	resp, err := http.ReadResponse(r, req)
	if err != nil {
		_ = conn.Close()
		return nil, nil, &EngineError{Op: "exec-start", Err: err}
	}
	if resp.StatusCode != http.StatusSwitchingProtocols && resp.StatusCode != http.StatusOK {
		answer, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10)) // a cut answer still carries the status
		_ = conn.Close()
		return nil, nil, unexpected("exec-start", resp.StatusCode, answer)
	}
	return conn, r, nil
}

// execCode reads the exit code of an exec whose stream ended; the engine may need a moment to record it.
func (e *Executor) execCode(ctx context.Context, id string) (int, error) {
	for range 50 {
		status, body, err := e.call(ctx, "exec-inspect", http.MethodGet, "/exec/"+id+"/json", nil, "", nil)
		if err != nil {
			return 0, err
		} else if status != http.StatusOK {
			return 0, unexpected("exec-inspect", status, body)
		}
		var state struct {
			Running  bool
			ExitCode int
		}
		if err := json.Unmarshal(body, &state); err != nil {
			return 0, &EngineError{Op: "exec-inspect", Status: status, Err: err}
		}
		if !state.Running {
			return state.ExitCode, nil
		}
		time.Sleep(100 * time.Millisecond)
	}
	return 0, &EngineError{Op: "exec-inspect", Message: "the exec still runs after its stream ended"}
}
