package contracttest_test

import (
	"context"
	"fmt"
	"net"
	"runtime"
	"testing"

	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/test/bufconn"

	"github.com/gplanchat/susan/internal/agentproto/contracttest"
	agentv1 "github.com/gplanchat/susan/internal/agentproto/nexus/agent/v1"
)

// recorder stands for *testing.T and keeps the failures instead of failing the test that runs the cases.
type recorder struct{ failures []string }

func (r *recorder) Helper() {}
func (r *recorder) Errorf(format string, args ...any) {
	r.failures = append(r.failures, fmt.Sprintf(format, args...))
}
func (r *recorder) Fatalf(format string, args ...any) {
	r.Errorf(format, args...)
	runtime.Goexit()
}

// A recipient that implements nothing must fail every case: a case that passes against it checks nothing.
func TestEveryCaseFailsAgainstARecipientThatDoesNothing(t *testing.T) {
	listener := bufconn.Listen(1 << 16)
	server := grpc.NewServer()
	agentv1.RegisterControlPlaneServer(server, agentv1.UnimplementedControlPlaneServer{})
	go server.Serve(listener) //nolint:errcheck // stopped below
	defer server.Stop()
	conn, err := grpc.NewClient("passthrough:///empty", grpc.WithTransportCredentials(insecure.NewCredentials()),
		grpc.WithContextDialer(func(ctx context.Context, _ string) (net.Conn, error) { return listener.DialContext(ctx) }))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()

	empty := contracttest.Server{
		Client: agentv1.NewControlPlaneClient(conn), RunID: "run-1", Token: "token",
		Cancel: func() {}, SeedStateFile: func([]byte) {},
		StoredStateFile: func() []byte { return nil }, Applied: func() []contracttest.Applied { return nil },
		Lost: func() []contracttest.LostRange { return nil },
	}
	cases := contracttest.Cases()
	if len(cases) == 0 {
		t.Fatal("the contract has no case")
	}
	for _, c := range cases {
		r := &recorder{}
		done := make(chan struct{})
		go func() {
			defer close(done)
			c.Run(r, empty)
		}()
		<-done
		if len(r.failures) == 0 {
			t.Errorf("%q passes against a recipient that does nothing", c.Name)
		}
	}
}
