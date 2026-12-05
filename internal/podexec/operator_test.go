package podexec

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"testing"
)

func TestAdmitFollowsTheAdmissionPolicyOfTheCluster(t *testing.T) {
	programs := []string{"psql", "vendor/bin/phpunit"}
	for name, c := range map[string]struct {
		command []string
		ok      bool
	}{
		"declared program":    {Command("/app", "/tmp/nexus-exec-1.pid", []string{"psql", "-c", "select 1"}), true},
		"undeclared program":  {Command("/app", "/tmp/nexus-exec-1.pid", []string{"sh", "-c", "id"}), false},
		"stop with TERM":      {StopCommand("/tmp/nexus-exec-1.pid", "TERM"), true},
		"stop with HUP":       {StopCommand("/tmp/nexus-exec-1.pid", "HUP"), false},
		"pid file elsewhere":  {Command("/app", "/etc/passwd", []string{"psql"}), false},
		"script changed":      {append([]string{"sh", "-c", "id; " + Script}, Command("/app", "/tmp/nexus-exec-1.pid", []string{"psql"})[3:]...), false},
		"stop pid file moved": {StopCommand("/var/run/x.pid", "KILL"), false},
		"too short":           {[]string{"sh", "-c", Script, "nexus-exec", "/app", "/tmp/nexus-exec-1.pid"}, false},
	} {
		err := Admit(c.command, programs)
		var refused *NotAdmittedError
		if c.ok && err != nil || !c.ok && !errors.As(err, &refused) {
			t.Errorf("%s: Admit = %v", name, err)
		}
	}
	err := Admit(Command("/app", "/tmp/nexus-exec-1.pid", []string{"sh", "-c", "id"}), programs)
	var refused *NotAdmittedError
	if !errors.As(err, &refused) || refused.Program != "sh" {
		t.Errorf("the refusal names the program: %+v", err)
	}
}

// startRelay starts a fake operator: it checks the request, then answers with the frames of a program that echoes its input on its
// output, writes a line on its error stream and exits with 7.
func startRelay(t *testing.T, status int) (string, chan *http.Request) {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	got := make(chan *http.Request, 1)
	go func() {
		conn, err := listener.Accept()
		if err != nil {
			return
		}
		defer conn.Close() //nolint:errcheck // the test ends
		r := bufio.NewReader(conn)
		req, err := http.ReadRequest(r)
		if err != nil {
			return
		}
		body, _ := io.ReadAll(req.Body)
		req.Body = io.NopCloser(bytes.NewReader(body))
		got <- req
		if status != http.StatusSwitchingProtocols {
			_, _ = io.WriteString(conn, "HTTP/1.1 "+strconv.Itoa(status)+" Forbidden\r\nContent-Length: 18\r\n\r\npsql is not listed")
			return
		}
		_, _ = io.WriteString(conn, "HTTP/1.1 101 Switching Protocols\r\nConnection: Upgrade\r\nUpgrade: nexus-exec\r\n\r\n")
		var input []byte
		for {
			kind, payload, err := ReadFrame(r)
			if err != nil || kind != FrameStdin {
				return
			}
			if len(payload) == 0 {
				break
			}
			input = append(input, payload...)
		}
		_ = WriteFrame(conn, FrameStdout, input)
		_ = WriteFrame(conn, FrameStderr, []byte("warning\n"))
		_ = WriteFrame(conn, FrameExit, []byte("7"))
	}()
	return "http://" + listener.Addr().String(), got
}

func TestTheOperatorTransportRelaysTheStreamsAndTheExitCode(t *testing.T) {
	endpoint, requests := startRelay(t, http.StatusSwitchingProtocols)
	call := OperatorCall(endpoint, "run-7", "token-7", "tools")
	var out, errOut bytes.Buffer
	code, err := call(context.Background(), Command("/state/work", "/tmp/nexus-exec-1.pid", []string{"cat"}), Streams{In: strings.NewReader("hello"), Out: &out, Err: &errOut})
	if err != nil || code != 7 || out.String() != "hello" || errOut.String() != "warning\n" {
		t.Fatalf("code = %d, err = %v, out = %q, err = %q", code, err, out.String(), errOut.String())
	}
	req := <-requests
	var body ExecRequest
	if err := json.NewDecoder(req.Body).Decode(&body); err != nil {
		t.Fatal(err)
	}
	if req.URL.Path != "/v1/exec" || req.Header.Get("X-Nexus-Run") != "run-7" || req.Header.Get("Authorization") != "Bearer token-7" ||
		body.Service != "tools" || !slices.Equal(body.Command[ProgramIndex:], []string{"cat"}) || !body.Stdin {
		t.Errorf("request = %s %v %+v", req.URL.Path, req.Header, body)
	}
}

func TestARefusalOfTheOperatorIsAnErrorThatCarriesItsMessage(t *testing.T) {
	endpoint, _ := startRelay(t, http.StatusForbidden)
	_, err := OperatorCall(endpoint, "run-7", "token-7", "tools")(context.Background(), Command("/", "/tmp/nexus-exec-1.pid", []string{"psql"}), Streams{Out: io.Discard, Err: io.Discard})
	var refused *OperatorRefusedError
	if !errors.As(err, &refused) || refused.Status != http.StatusForbidden || refused.Message != "psql is not listed" {
		t.Fatalf("err = %v", err)
	}
}
