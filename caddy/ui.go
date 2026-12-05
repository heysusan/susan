package nexusdashboard

import (
	"net/http"

	"github.com/caddyserver/caddy/v2"
	"github.com/caddyserver/caddy/v2/caddyconfig/caddyfile"
	"github.com/caddyserver/caddy/v2/caddyconfig/httpcaddyfile"
	"github.com/caddyserver/caddy/v2/modules/caddyhttp"

	"github.com/gplanchat/susan/internal/runs/ui/webui"
)

func init() {
	caddy.RegisterModule(new(UI))
	httpcaddyfile.RegisterHandlerDirective("nexus_dashboard_ui", parseUICaddyfile)
	httpcaddyfile.RegisterDirectiveOrder("nexus_dashboard_ui", httpcaddyfile.Before, "respond")
}

// UI serves the frontend embedded in the module: the dashboard at its root and the workflow editor at "editor".
// It answers every request it receives, so it belongs in the route that is left once the API and the hub are routed.
type UI struct {
	files http.Handler
}

func (*UI) CaddyModule() caddy.ModuleInfo {
	return caddy.ModuleInfo{ID: "http.handlers.nexus_dashboard_ui", New: func() caddy.Module { return new(UI) }}
}

func (u *UI) Provision(caddy.Context) error {
	files, err := webui.Handler()
	if err != nil {
		return err
	}
	u.files = files
	return nil
}

func (u *UI) ServeHTTP(w http.ResponseWriter, r *http.Request, _ caddyhttp.Handler) error {
	u.files.ServeHTTP(w, r)
	return nil
}

// UnmarshalCaddyfile reads the directive, which has no argument and no block:
//
//	nexus_dashboard_ui
func (*UI) UnmarshalCaddyfile(d *caddyfile.Dispenser) error {
	d.Next() // the directive name
	if d.NextArg() {
		return d.ArgErr()
	}
	if d.NextBlock(d.Nesting()) {
		return d.Err("the nexus_dashboard_ui directive takes no block: it serves the frontend embedded in the module and has nothing to configure")
	}
	return nil
}

func parseUICaddyfile(h httpcaddyfile.Helper) (caddyhttp.MiddlewareHandler, error) {
	var ui UI
	err := ui.UnmarshalCaddyfile(h.Dispenser)
	return &ui, err
}

var (
	_ caddy.Provisioner           = (*UI)(nil)
	_ caddyhttp.MiddlewareHandler = (*UI)(nil)
	_ caddyfile.Unmarshaler       = (*UI)(nil)
)
