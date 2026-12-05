// Package httpapi is the driving adapter that serves the servers operations of api/openapi.yaml.
// api.gen.go is generated from that contract (see generate.go); this file only translates.
package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"

	"github.com/gplanchat/susan/internal/servers/application"
	"github.com/gplanchat/susan/internal/servers/domain"
)

const problemBase = "https://nexus-dashboard.example/problems/"

type Server struct {
	list     *application.ListServers
	register *application.RegisterServer
	remove   *application.RemoveServer
	log      *slog.Logger
}

func NewServer(list *application.ListServers, register *application.RegisterServer, remove *application.RemoveServer, log *slog.Logger) *Server {
	return &Server{list: list, register: register, remove: remove, log: log}
}

// Handler serves the routes of the contract, at the root.
func (s *Server) Handler() http.Handler {
	strict := NewStrictHandlerWithOptions(s, nil, StrictHTTPServerOptions{
		RequestErrorHandlerFunc:  func(w http.ResponseWriter, _ *http.Request, _ error) { writeProblem(w, invalidBody()) },
		ResponseErrorHandlerFunc: s.internalError,
	})
	return HandlerWithOptions(strict, StdHTTPServerOptions{
		ErrorHandlerFunc: func(w http.ResponseWriter, _ *http.Request, _ error) { writeProblem(w, invalidBody()) },
	})
}

func (s *Server) ListServers(ctx context.Context, _ ListServersRequestObject) (ListServersResponseObject, error) {
	statuses, err := s.list.Execute(ctx)
	if err != nil {
		return nil, err
	}
	items := make([]ServerEntry, 0, len(statuses))
	for _, st := range statuses {
		items = append(items, entry(st))
	}
	return ListServers200JSONResponse(ServerList{Items: items}), nil
}

func (s *Server) RegisterServer(ctx context.Context, req RegisterServerRequestObject) (RegisterServerResponseObject, error) {
	if req.Body == nil {
		return RegisterServer400ApplicationProblemPlusJSONResponse(invalidBody()), nil
	}
	server, err := s.register.Execute(ctx, req.Body.Name, req.Body.Url)
	var (
		badName *domain.InvalidNameError
		badURL  *domain.InvalidAddressError
		name    *application.NameTakenError
		address *application.AddressTakenError
	)
	switch {
	case errors.As(err, &badName):
		return RegisterServer400ApplicationProblemPlusJSONResponse(invalidName(badName.Problem)), nil
	case errors.As(err, &badURL):
		return RegisterServer400ApplicationProblemPlusJSONResponse(invalidAddress(badURL.Problem)), nil
	case errors.As(err, &name):
		return RegisterServer409ApplicationProblemPlusJSONResponse(problem(http.StatusConflict, "server-name-taken", "Server name already used", ProblemCodeServerNameTaken,
			"A server already has this name, ignoring case. Choose another name or remove the existing server.")), nil
	case errors.As(err, &address):
		return RegisterServer409ApplicationProblemPlusJSONResponse(problem(http.StatusConflict, "server-url-taken", "Server address already used", ProblemCodeServerUrlTaken,
			"A server is already registered at this address. Remove it first to register it again under another name.")), nil
	case err != nil:
		return nil, err
	}
	// Registering does not check the server: it may start later. The list does.
	return RegisterServer201JSONResponse(ServerEntry{
		Id: string(server.ID()), Name: string(server.Name()), Url: server.Address().String(), RegisteredAt: server.RegisteredAt(),
		Reachability: Reachability{State: Unknown, Reason: nil, CheckedAt: server.RegisteredAt()},
	}), nil
}

func (s *Server) RemoveServer(ctx context.Context, req RemoveServerRequestObject) (RemoveServerResponseObject, error) {
	err := s.remove.Execute(ctx, domain.ServerID(req.Id))
	var missing *application.ServerNotFoundError
	switch {
	case errors.As(err, &missing):
		return RemoveServer404ApplicationProblemPlusJSONResponse(problem(http.StatusNotFound, "server-not-found", "Server not found", ProblemCodeServerNotFound,
			"No server has this identifier. List the registered servers with GET /servers.")), nil
	case err != nil:
		return nil, err
	}
	return RemoveServer204Response{}, nil
}

// Failures that no handler expected end here, the one place they are logged and turned into a response.
func (s *Server) internalError(w http.ResponseWriter, r *http.Request, err error) {
	s.log.ErrorContext(r.Context(), "request failed", "method", r.Method, "path", r.URL.Path, "error", err, "cause", rootCause(err))
	writeProblem(w, problem(http.StatusInternalServerError, "internal-error", "Internal error", ProblemCodeInternalError,
		"The server could not process the request. Retry in a few moments; if it keeps failing, check the server logs."))
}

// rootCause is the deepest error of a chain: the stable messages of the layers say what failed, the root says why.
func rootCause(err error) error {
	for {
		next := errors.Unwrap(err)
		if next == nil {
			return err
		}
		err = next
	}
}

func entry(st application.ServerStatus) ServerEntry {
	state, reason := Reachable, (*ReachabilityReason)(nil)
	if !st.Probe.Reachable {
		state = Unreachable
		if st.Probe.Reason != application.ReasonNone {
			r := ReachabilityReason(st.Probe.Reason)
			reason = &r
		}
	}
	return ServerEntry{
		Id: string(st.Server.ID()), Name: string(st.Server.Name()), Url: st.Server.Address().String(),
		RegisteredAt: st.Server.RegisteredAt(),
		Reachability: Reachability{State: state, Reason: reason, CheckedAt: st.CheckedAt},
	}
}

func invalidName(p domain.NameProblem) Problem {
	detail := map[domain.NameProblem]string{
		domain.NameEmpty:                "The name is empty. Give the name of the project the server serves.",
		domain.NameTooLong:              "The name is longer than 64 characters.",
		domain.NameHasControlCharacters: "The name contains a control character such as a line break.",
	}[p]
	return problem(http.StatusBadRequest, "invalid-server-name", "Invalid server name", ProblemCodeInvalidServerName, detail)
}

func invalidAddress(p domain.AddressProblem) Problem {
	detail := map[domain.AddressProblem]string{
		domain.AddressEmpty:           "The address is empty. Give the address of the awf serve, for example http://127.0.0.1:2511.",
		domain.AddressNotAbsolute:     "The address is not absolute. Start it with http:// or https://, for example http://127.0.0.1:2511.",
		domain.AddressScheme:          "The address must start with http:// or https://.",
		domain.AddressCredentials:     "The address contains a user name or a password. Remove them: the dashboard does not send credentials.",
		domain.AddressQueryOrFragment: "The address contains a query string or a fragment. Give only the base address of the server.",
	}[p]
	return problem(http.StatusBadRequest, "invalid-server-url", "Invalid server address", ProblemCodeInvalidServerUrl, detail)
}

func invalidBody() Problem {
	return problem(http.StatusBadRequest, "invalid-request", "Invalid request", ProblemCodeInvalidRequest,
		"The request body must be a JSON object with a name and a url, both strings.")
}

func problem(status int, slug, title string, code ProblemCode, detail string) Problem {
	return Problem{Type: problemBase + slug, Title: title, Status: status, Code: code, Detail: &detail}
}

func writeProblem(w http.ResponseWriter, p Problem) {
	w.Header().Set("Content-Type", "application/problem+json")
	w.WriteHeader(p.Status)
	// The client may have gone; there is nothing left to tell it.
	_ = json.NewEncoder(w).Encode(p)
}
