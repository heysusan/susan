package podexec

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
)

// This file holds the transport of nexus-exec through the operator, for the docker engine: the agent has no right on the
// engine, the operator runs the command in the container of the service after it admitted it with Admit, the rule of the
// admission policy of the cluster.

// Call runs one command in the container and returns its exit code; an error means the call itself failed.
type Call = call

// RunWith executes argv in dir through do, like Run: when ctx ends first, the program gets SIGTERM, then SIGKILL after Grace.
func RunWith(ctx context.Context, do Call, dir string, argv []string, s Streams) (int, error) {
	id := make([]byte, 8)
	if _, err := rand.Read(id); err != nil {
		return 0, err
	}
	return run(ctx, do, PidFilePrefix+hex.EncodeToString(id)+".pid", dir, argv, s, Grace)
}

// PidFilePrefix starts the name of every pid file of nexus-exec; the admission rule checks it.
const PidFilePrefix = "/tmp/nexus-exec-"

// NotAdmittedError says a command is not one nexus-exec may run in the container: not of a fixed shape, or a program the
// service does not declare. Program is the program asked, when the command names one.
type NotAdmittedError struct{ Program string }

func (*NotAdmittedError) Error() string {
	return "the command is not admitted: the program is not declared for the service (label nexus.exec)"
}

// Admit applies the rule of the admission policy of the cluster (deploy/helm/nexus-factory/files/exec-policy.yaml) to a
// command: the shape of Command with a program of the list, or the shape of StopCommand with TERM or KILL.
func Admit(command, programs []string) error {
	if len(command) >= 6 && command[0] == "sh" && command[1] == "-c" {
		switch {
		case len(command) > ProgramIndex && command[2] == Script && command[3] == "nexus-exec" && strings.HasPrefix(command[5], PidFilePrefix):
			if slices.Contains(programs, command[ProgramIndex]) {
				return nil
			}
			return &NotAdmittedError{Program: command[ProgramIndex]}
		case len(command) == 6 && command[2] == StopScript && command[3] == "nexus-exec-stop" && strings.HasPrefix(command[4], PidFilePrefix) &&
			(command[5] == "TERM" || command[5] == "KILL"):
			return nil
		}
	}
	program := ""
	if len(command) > ProgramIndex {
		program = command[ProgramIndex]
	}
	return &NotAdmittedError{Program: program}
}

// Frame kinds of the stream between nexus-exec and the operator, in the layout of the multiplexed stream of Docker: one byte
// of kind, three of zero, four of length (big endian), then the payload.
const (
	FrameStdin  byte = 0 // from nexus-exec: input; an empty payload closes it
	FrameStdout byte = 1
	FrameStderr byte = 2
	FrameExit   byte = 3 // the exit code, in decimal: the last frame
)

// WriteFrame writes one frame.
func WriteFrame(w io.Writer, kind byte, payload []byte) error {
	header := make([]byte, 8)
	header[0] = kind
	binary.BigEndian.PutUint32(header[4:], uint32(len(payload)))
	if _, err := w.Write(append(header, payload...)); err != nil {
		return err
	}
	return nil
}

// ReadFrame reads one frame.
func ReadFrame(r io.Reader) (byte, []byte, error) {
	header := make([]byte, 8)
	if _, err := io.ReadFull(r, header); err != nil {
		return 0, nil, err
	}
	payload := make([]byte, binary.BigEndian.Uint32(header[4:]))
	if _, err := io.ReadFull(r, payload); err != nil {
		return 0, nil, err
	}
	return header[0], payload, nil
}

// ExecRequest is the body of POST /v1/exec: the service of the run and the command, of the shape of Command or StopCommand.
type ExecRequest struct {
	Service string   `json:"service"`
	Command []string `json:"command"`
	Stdin   bool     `json:"stdin"`
}

// ExecPath is the path of the operator that runs a command for nexus-exec.
const ExecPath = "/v1/exec"

// OperatorRefusedError says the operator did not run the command: Status and Message are its answer (403 for a program
// that is not declared).
type OperatorRefusedError struct {
	Status  int
	Message string
}

func (*OperatorRefusedError) Error() string { return "the operator did not run the command" }

// StreamError says the stream with the operator ended before the exit code of the program.
type StreamError struct{ cause error }

func (*StreamError) Error() string   { return "the stream with the operator ended before the exit code" }
func (e *StreamError) Unwrap() error { return e.cause }

// OperatorCall returns a Call that runs each command through the operator at endpoint (http://host:port), for the service
// of the run, with the token of the run.
func OperatorCall(endpoint, run, token, service string) Call {
	return func(ctx context.Context, command []string, s Streams) (int, error) {
		target, err := url.Parse(endpoint)
		if err != nil {
			return 0, err
		}
		body, err := json.Marshal(ExecRequest{Service: service, Command: command, Stdin: s.In != nil})
		if err != nil {
			return 0, err
		}
		conn, err := (&net.Dialer{}).DialContext(ctx, "tcp", target.Host)
		if err != nil {
			return 0, err
		}
		defer conn.Close() //nolint:errcheck // the stream is over
		stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
		defer stop()

		req, err := http.NewRequest(http.MethodPost, "http://"+target.Host+ExecPath, bytes.NewReader(body))
		if err != nil {
			return 0, err
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Connection", "Upgrade")
		req.Header.Set("Upgrade", "nexus-exec")
		req.Header.Set("X-Nexus-Run", run)
		req.Header.Set("Authorization", "Bearer "+token)
		if err := req.Write(conn); err != nil {
			return 0, err
		}
		r := bufio.NewReader(conn)
		resp, err := http.ReadResponse(r, req)
		if err != nil {
			return 0, err
		}
		if resp.StatusCode != http.StatusSwitchingProtocols {
			message, _ := io.ReadAll(io.LimitReader(resp.Body, 4096)) // a cut message still says why
			_ = resp.Body.Close()
			return 0, &OperatorRefusedError{Status: resp.StatusCode, Message: strings.TrimSpace(string(message))}
		}
		go sendInput(conn, s.In)
		for {
			kind, payload, err := ReadFrame(r)
			if err != nil {
				return 0, &StreamError{cause: err}
			}
			switch kind {
			case FrameStdout:
				_, err = s.Out.Write(payload)
			case FrameStderr:
				_, err = s.Err.Write(payload)
			case FrameExit:
				code, err := strconv.Atoi(string(payload))
				if err != nil {
					return 0, &StreamError{cause: err}
				}
				return code, nil
			}
			if err != nil {
				return 0, &StreamError{cause: err}
			}
		}
	}
}

// sendInput copies the input in frames, then closes it with an empty frame. A write that fails means the stream is over: the
// reader of the stream reports it.
func sendInput(w io.Writer, in io.Reader) {
	if in != nil {
		buf := make([]byte, 32<<10)
		for {
			n, err := in.Read(buf)
			if n > 0 && WriteFrame(w, FrameStdin, buf[:n]) != nil {
				return
			}
			if err != nil {
				break
			}
		}
	}
	_ = WriteFrame(w, FrameStdin, nil)
}
