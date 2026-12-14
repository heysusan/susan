// Package webui embeds the built frontend of web/: the dashboard page, the workflow editor and their scripts.
// The files in dist are the output of scripts/build-web.sh and are versioned, so that a Caddy built with
// `xcaddy build --with github.com/gplanchat/susan` needs neither npm nor a folder to deploy next to it.
package webui

import (
	"bytes"
	"embed"
	"html"
	"io/fs"
	"net"
	"net/http"
	"strconv"
	"strings"
)

//go:embed all:dist
var dist embed.FS

// Edition is the product the frontend is served as: Solo on a workstation with Docker, Nexus in the Kubernetes cluster.
type Edition string

const (
	Solo  Edition = "solo"
	Nexus Edition = "nexus"
)

// pages are the addresses of the pages other than the dashboard, with the file that holds each of them.
var pages = map[string]string{"/editor": "/editor.html", "/servers": "/servers.html", "/requests": "/requests.html", "/backlog": "/backlog.html", "/costs": "/costs.html", "/board": "/board.html", "/clients": "/clients.html", "/client": "/client.html", "/budget": "/budget.html"}

// runPage holds the page of one run, served at "/runs/<id>" for an identifier of one segment.
const runPage = "/run.html"

// soloMarker is the attribute the HTML sources carry on <html>; Pages replaces it with the edition of the server.
var soloMarker = []byte(`data-edition="solo"`)

// hubMarker is the default address of the Mercure hub the HTML sources carry on <html>; Pages replaces it with the
// configured address, when there is one.
var hubMarker = []byte(`data-mercure-hub="/.well-known/mercure"`)

// forgeMarker is the empty public address of the forge the HTML sources carry on <html>; Pages fills it.
var forgeMarker = []byte(`data-forge-url=""`)

// localWritesMarker is the attribute the HTML sources carry on <html>; Pages sets it to true on a loopback host.
var localWritesMarker = []byte(`data-local-writes="false"`)

// Handler serves the frontend: the dashboard at "/", the workflow editor at "/editor" and the AWF servers at "/servers", the requests to answer at "/requests", the backlog at "/backlog", the costs at "/costs", the change board at "/board", the clients at "/clients", the page of a client at "/client" and the budget at "/budget".
// It serves the Solo edition: the Caddy module has no edition setting.
func Handler() (http.Handler, error) {
	files, err := fs.Sub(dist, "dist")
	if err != nil {
		return nil, &UnreadableFrontendError{cause: err}
	}
	return Pages(http.FileServerFS(files), Solo, "", "", false), nil
}

// Pages answers the short address of each page ("/editor", "/servers", "/requests", "/backlog", "/costs", "/board", "/clients", "/client", "/budget", "/runs/<id>") with its file, and passes every other
// request to files. It lets a binary that serves the built frontend from a folder have the same addresses as the one that embeds it.
// Each page ("/" included) is served with the data-edition attribute of edition, so that its first paint has the right colours,
// and with the data-mercure-hub attribute of hubURL, escaped for HTML; an empty hubURL leaves the default address. Its
// data-forge-url attribute holds forgeURL, the public address of the forge, escaped for HTML.
// On a loopback host (LocalHost), or on any host when sso is true, its data-local-writes attribute is set to true.
// A page asked by its file name ("/board.html") is served the same way as at its short address.
func Pages(files http.Handler, edition Edition, hubURL, forgeURL string, sso bool) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// The file names stay the same from one build to the next: no-cache makes the browser check Last-Modified before
		// it uses a copy, so an update is seen at the next load instead of after a heuristic delay.
		w.Header().Set("Cache-Control", "no-cache")
		file, ok := pages[r.URL.Path]
		if id, run := strings.CutPrefix(r.URL.Path, "/runs/"); run && id != "" && !strings.Contains(id, "/") {
			file, ok = runPage, true // the identifier stays in the address: the page reads it there
		}
		// A page opened at its file name (/board.html) gets the same attributes as at its short address.
		if !ok && r.URL.Path != "/" && !strings.HasSuffix(r.URL.Path, ".html") {
			files.ServeHTTP(w, r)
			return
		}
		page := r.Clone(r.Context())
		if ok {
			page.URL.Path = file
		}
		if page.Method == http.MethodHead {
			page.Method = http.MethodGet // the body is needed to count the length a HEAD answer announces
		}
		buf := &bufferedResponse{header: http.Header{}, status: http.StatusOK}
		files.ServeHTTP(buf, page)
		body := bytes.Replace(buf.body.Bytes(), soloMarker, []byte(`data-edition="`+string(edition)+`"`), 1)
		if hubURL != "" {
			body = bytes.Replace(body, hubMarker, []byte(`data-mercure-hub="`+html.EscapeString(hubURL)+`"`), 1)
		}
		if forgeURL != "" {
			body = bytes.Replace(body, forgeMarker, []byte(`data-forge-url="`+html.EscapeString(forgeURL)+`"`), 1)
		}
		if sso || LocalHost(r) {
			body = bytes.Replace(body, localWritesMarker, []byte(`data-local-writes="true"`), 1)
		}
		for k, v := range buf.header {
			w.Header()[k] = v
		}
		if w.Header().Get("Content-Length") != "" {
			w.Header().Set("Content-Length", strconv.Itoa(len(body)))
		}
		w.WriteHeader(buf.status)
		if r.Method != http.MethodHead {
			_, _ = w.Write(body) // ponytail: a client gone mid-write has nothing left to tell
		}
	})
}

// bufferedResponse holds the response of a page until its edition is set.
type bufferedResponse struct {
	header http.Header
	status int
	body   bytes.Buffer
}

func (b *bufferedResponse) Header() http.Header         { return b.header }
func (b *bufferedResponse) WriteHeader(status int)      { b.status = status }
func (b *bufferedResponse) Write(p []byte) (int, error) { return b.body.Write(p) }

// UnreadableFrontendError means the embedded frontend cannot be opened; the binary was built without it.
type UnreadableFrontendError struct{ cause error }

func (*UnreadableFrontendError) Error() string {
	return "The embedded frontend cannot be read: rebuild the module with the dist folder of internal/runs/ui/webui."
}

func (e *UnreadableFrontendError) Unwrap() error { return e.cause }

// LocalHost reports whether r is served on localhost, a name under .localhost or a loopback address, whatever the port.
func LocalHost(r *http.Request) bool {
	host, _, err := net.SplitHostPort(r.Host)
	if err != nil {
		host = r.Host // no port
	}
	host = strings.ToLower(strings.Trim(host, "[]"))
	if host == "localhost" || strings.HasSuffix(host, ".localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}
