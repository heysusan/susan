package main

import (
	"bufio"
	"encoding/json"
	"net"
	"net/http"
	"testing"

	"github.com/gplanchat/susan/internal/podexec"
)

// fakeOperator answers one call of nexus-exec with the exit code 5, and gives the request it read.
func fakeOperator(t *testing.T) (string, chan podexec.ExecRequest) {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	got := make(chan podexec.ExecRequest, 1)
	go func() {
		conn, err := listener.Accept()
		if err != nil {
			return
		}
		defer conn.Close() //nolint:errcheck // the test ends
		req, err := http.ReadRequest(bufio.NewReader(conn))
		if err != nil {
			return
		}
		var body podexec.ExecRequest
		_ = json.NewDecoder(req.Body).Decode(&body)
		got <- body
		_, _ = conn.Write([]byte("HTTP/1.1 101 Switching Protocols\r\nConnection: Upgrade\r\nUpgrade: nexus-exec\r\n\r\n"))
		_ = podexec.WriteFrame(conn, podexec.FrameExit, []byte("5"))
	}()
	return "http://" + listener.Addr().String(), got
}

// On the docker engine, the operator runs the command: NEXUS_EXEC_ENDPOINT chooses it over the API of the cluster.
func TestTheEndpointOfTheOperatorChoosesTheOperatorTransport(t *testing.T) {
	endpoint, got := fakeOperator(t)
	t.Setenv("NEXUS_EXEC_ENDPOINT", endpoint)
	t.Setenv("NEXUS_AGENT_RUN_ID", "run-7")
	t.Setenv("NEXUS_AGENT_TOKEN", "token-7")
	t.Setenv("NEXUS_POD_NAME", "")
	if code := run([]string{"tools", "--", "psql", "-c", "select 1"}); code != 5 {
		t.Fatalf("code = %d, want the exit code of the program", code)
	}
	if body := <-got; body.Service != "tools" || body.Command[podexec.ProgramIndex] != "psql" {
		t.Errorf("request = %+v", body)
	}
}

func TestWithoutATransportTheUsageIsRefused(t *testing.T) {
	for _, name := range []string{"NEXUS_EXEC_ENDPOINT", "NEXUS_POD_NAME", "NEXUS_POD_NAMESPACE"} {
		t.Setenv(name, "")
	}
	if code := run([]string{"tools", "--", "psql"}); code != exitUsage {
		t.Fatalf("code = %d, want %d", code, exitUsage)
	}
}

func TestARefusalOfTheOperatorIsAFailedCall(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	go func() {
		conn, err := listener.Accept()
		if err != nil {
			return
		}
		defer conn.Close() //nolint:errcheck // the test ends
		_, _ = http.ReadRequest(bufio.NewReader(conn))
		_, _ = conn.Write([]byte("HTTP/1.1 403 Forbidden\r\nContent-Length: 2\r\n\r\nno"))
	}()
	t.Setenv("NEXUS_EXEC_ENDPOINT", "http://"+listener.Addr().String())
	t.Setenv("NEXUS_AGENT_RUN_ID", "run-7")
	t.Setenv("NEXUS_AGENT_TOKEN", "token-7")
	if code := run([]string{"tools", "--", "sh"}); code != exitCall {
		t.Fatalf("code = %d, want %d", code, exitCall)
	}
}
