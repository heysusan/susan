package httpapi

import (
	"net/http"
	"net/url"
	"strings"
)

// sameSite answers 403 cross_site_request to a browser that writes items, marks a favorite client, changes a budget cap
// or cancels a run from another site: a POST on /items, a POST or a PATCH under /items/, a PUT or a DELETE under
// /clients/, a PUT on /projects/{name}/budget, or a POST on /runs/{id}/cancellation or
// /repositories/{owner}/{repo}/preparation whose Sec-Fetch-Site is cross-site, or whose Origin is not the host of the
// request. A client outside a browser sends neither header and passes.
func sameSite(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p := r.URL.Path
		guarded := p == "/items" || strings.HasPrefix(p, "/items/") ||
			(strings.HasPrefix(p, "/runs/") && strings.HasSuffix(p, "/cancellation")) ||
			(strings.HasPrefix(p, "/repositories/") && strings.HasSuffix(p, "/preparation"))
		write := r.Method == http.MethodPost || (r.Method == http.MethodPatch && strings.HasPrefix(p, "/items/"))
		if strings.HasPrefix(p, "/clients/") && (r.Method == http.MethodPut || r.Method == http.MethodDelete) {
			guarded, write = true, true
		}
		if r.Method == http.MethodPut && isBudget(p) && crossSite(r) {
			writeProblem(w, problem(http.StatusForbidden, "cross-site-request", "Cross-site request", ProblemCodeCrossSiteRequest,
				"Cross-site requests cannot change a budget cap. Send the request from the dashboard page or from a client outside a browser."))
			return
		}
		if write && guarded && crossSite(r) {
			writeProblem(w, problem(http.StatusForbidden, "cross-site-request", "Cross-site request", ProblemCodeCrossSiteRequest,
				"Cross-site requests cannot write items. Send the request from the dashboard page or from a client outside a browser."))
			return
		}
		next.ServeHTTP(w, r)
	})
}

func crossSite(r *http.Request) bool {
	if r.Header.Get("Sec-Fetch-Site") == "cross-site" {
		return true
	}
	origin := r.Header.Get("Origin")
	if origin == "" {
		return false
	}
	u, err := url.Parse(origin)
	return err != nil || origin == "null" || !strings.EqualFold(u.Host, r.Host)
}
