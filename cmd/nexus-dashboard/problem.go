package main

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"strconv"
	"strings"

	"github.com/gplanchat/susan/internal/projects/ui/httpapi"
)

// The problems that the relay writes itself (design D3).
const (
	routeNotRelayedTitle  = "Route not relayed"
	routeNotRelayedDetail = "The dashboard relays only the list, read, cancel, events, usage and stack check routes of the operator."

	operatorUnreachableTitle  = "Operator unreachable"
	operatorUnreachableDetail = "The dashboard could not reach the operator. Check that the operator is running, then try again."

	operatorUnauthorizedTitle  = "Operator returned 401 to the dashboard"
	operatorUnauthorizedDetail = "The operator returned 401 to the API token of the dashboard. Restart the dashboard so that it reads the operator API token again."
)

// problemDocument encodes an RFC 9457 document whose type is the base of the API followed by the code, its _ turned into -.
func problemDocument(status int, code, title, detail string) []byte {
	doc, _ := json.Marshal(struct { //nolint:errcheck // strings and an int always encode
		Type   string `json:"type"`
		Title  string `json:"title"`
		Status int    `json:"status"`
		Code   string `json:"code"`
		Detail string `json:"detail"`
	}{httpapi.ProblemBase + strings.ReplaceAll(code, "_", "-"), title, status, code, detail})
	return doc
}

// writeProblem writes a problem that the dashboard answers itself.
func writeProblem(w http.ResponseWriter, status int, code, title, detail string) {
	doc := problemDocument(status, code, title, detail)
	w.Header().Set("Content-Type", "application/problem+json")
	w.Header().Set("Content-Length", strconv.Itoa(len(doc)))
	w.WriteHeader(status)
	_, _ = w.Write(doc)
}

// problemResponse builds a problem response that replaces a response of the operator.
func problemResponse(req *http.Request, status int, code, title, detail string) *http.Response {
	doc := problemDocument(status, code, title, detail)
	return &http.Response{
		StatusCode: status, Status: strconv.Itoa(status) + " " + http.StatusText(status),
		Proto: "HTTP/1.1", ProtoMajor: 1, ProtoMinor: 1,
		// Content-Length too: the proxy flushes each write (FlushInterval -1), so the server would not compute it.
		Header:        http.Header{"Content-Type": {"application/problem+json"}, "Content-Length": {strconv.Itoa(len(doc))}},
		Body:          io.NopCloser(bytes.NewReader(doc)),
		ContentLength: int64(len(doc)),
		Request:       req,
	}
}
