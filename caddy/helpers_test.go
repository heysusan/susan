package nexusdashboard_test

import (
	"net/http"

	"github.com/caddyserver/caddy/v2/modules/caddyhttp"
)

func caddyNext(f func(http.ResponseWriter, *http.Request) error) caddyhttp.Handler {
	return caddyhttp.HandlerFunc(f)
}
