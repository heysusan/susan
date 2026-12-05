package main

import (
	"context"
	"io/fs"
	"net/http"
	"os"
	"os/signal"
	"os/user"
	"time"

	"github.com/gplanchat/susan/internal/susancli/application"
	"github.com/gplanchat/susan/internal/susancli/infrastructure/httpclient"
	"github.com/gplanchat/susan/internal/susancli/infrastructure/projectdir"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	code := Execute(ctx, os.Args[1:], Deps{
		Open:      func() (Session, error) { return openSession(os.UserConfigDir) },
		Requester: requester,
		Stdout:    os.Stdout, Stderr: os.Stderr,
		ConfigDir: os.UserConfigDir,
		Stacks:    projectdir.New(),
		SoloToken: func(ctx context.Context, project string) ([]byte, error) {
			return dockerToken(ctx, execRunner, project)
		},
	})
	stop()
	os.Exit(code)
}

// requester is the name of the system user, or an empty string when the system does not give it: the name is
// declarative and a submission goes without it.
func requester() string {
	u, err := user.Current()
	if err != nil {
		return ""
	}
	return u.Username
}

func open(configDir func() (string, error)) (application.Dashboard, error) {
	session, err := openSession(configDir)
	return session.Dashboard, err
}

// openSession builds the dashboard client and keeps the address it read, which the failure texts cite.
func openSession(configDir func() (string, error)) (Session, error) {
	read, stat := os.ReadFile, os.Stat
	dir, err := configDir()
	if err != nil {
		// No configuration directory: only the environment can give the address and the token.
		read = func(string) ([]byte, error) { return nil, fs.ErrNotExist }
		stat = func(string) (fs.FileInfo, error) { return nil, fs.ErrNotExist }
	}
	settings, err := LoadSettings(os.Getenv, dir, read, stat)
	if err != nil {
		return Session{}, err
	}
	// No overall Timeout on the client: it would cut the stream of watch.
	transport := &http.Transport{Proxy: http.ProxyFromEnvironment, ResponseHeaderTimeout: 30 * time.Second}
	return Session{
		Dashboard: httpclient.New(settings.Endpoint, settings.Token, &http.Client{Transport: transport}),
		Endpoint:  settings.Endpoint.URL(""),
	}, nil
}
