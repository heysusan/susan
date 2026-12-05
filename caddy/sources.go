package nexusdashboard

import (
	"log/slog"
	"net"
	"net/url"
	"time"

	"github.com/gplanchat/susan/internal/runs/application"
	"github.com/gplanchat/susan/internal/runs/infrastructure/otlp"
)

// ServeServer is an awf serve server declared in the Caddyfile: its address and the project it runs for.
// awf serve does not choose the project per request, so each project has its own server.
type ServeServer struct {
	Address string `json:"address,omitempty"`
	Project string `json:"project,omitempty"`
}

func (h *Handler) validateSources() error {
	if h.OTLPListen == "" {
		switch {
		case h.OTLPTraceRetention != 0:
			return errOTLPRetentionAlone
		case h.OTLPMaxTraces != 0:
			return errOTLPMaxAlone
		}
	} else if _, _, err := net.SplitHostPort(h.OTLPListen); err != nil {
		return errOTLPBadAddress
	}
	if h.OTLPTraceRetention < 0 {
		return errOTLPBadRetention
	}
	if h.OTLPMaxTraces < 0 {
		return errOTLPBadMax
	}
	for _, s := range h.AwfServe {
		u, err := url.Parse(s.Address)
		switch {
		case s.Project == "" || s.Address == "":
			return errServeIncomplete
		case err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "":
			return errServeBadAddress
		case u.Scheme == "http" && h.ServeTLS != nil:
			return errServePlainWithTLS
		}
	}
	return nil
}

// declared are the servers of the Caddyfile; serveDirectory adds the ones registered through the API.
func (h *Handler) declared() []application.ServeTarget {
	targets := make([]application.ServeTarget, 0, len(h.AwfServe))
	for _, s := range h.AwfServe {
		targets = append(targets, application.ServeTarget{Project: s.Project, Address: s.Address})
	}
	return targets
}

// startOTLP opens the receiver when otlp_listen is set; it opens no port otherwise. It returns the source and what
// stops the server.
func (h *Handler) startOTLP(log *slog.Logger) (application.RunSource, func(), error) {
	if h.OTLPListen == "" {
		return nil, func() {}, nil
	}
	lis, err := otlp.Listen(h.OTLPListen)
	if err != nil {
		return nil, nil, &OTLPListenError{Address: h.OTLPListen, Cause: err}
	}
	var opts []otlp.Option
	if h.OTLPTraceRetention > 0 {
		opts = append(opts, otlp.WithRetention(time.Duration(h.OTLPTraceRetention)))
	}
	if h.OTLPMaxTraces > 0 {
		opts = append(opts, otlp.WithMaxTraces(h.OTLPMaxTraces))
	}
	receiver := otlp.New(log, opts...)
	server := otlp.NewServer(receiver)
	go func() { // a failed Serve only stops the traces: the other sources keep serving
		if err := server.Serve(lis); err != nil {
			log.Error("otlp receiver stopped", "address", h.OTLPListen, "error", err)
		}
	}()
	return receiver, server.Stop, nil
}
