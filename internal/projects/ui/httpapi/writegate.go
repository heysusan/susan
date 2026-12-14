package httpapi

import (
	"net/http"
	"strings"
)

// writeGate answers 403 sign_in_required to a POST that starts a run (/items/<id>/runs, /items/<id>/merge), opens a pull
// request (/items/<id>/pull-request), cancels a run (/runs/<id>/cancellation) or commits the preparation of a repository
// (/repositories/<owner>/<repo>/preparation), and to a PUT on a budget (/projects/<name>/budget), when LocalWrites is
// set and false for the request (design D9, budget-caps D8): nothing is started, cancelled nor sent to the operator.
// POST /runs, the orders of the client token, and every other route pass. A nil LocalWrites lets every write through.
func (s *Server) writeGate(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if s.LocalWrites != nil && !s.LocalWrites(r) {
			if r.Method == http.MethodPost && startsOrStopsRun(r.URL.Path) {
				writeProblem(w, problem(http.StatusForbidden, "sign-in-required", "Sign-in required", ProblemCodeSignInRequired,
					"Starting or cancelling a run needs the dashboard on localhost or behind the Forgejo sign-in. Open the dashboard on localhost, or ask the administrator to enable the sign-in."))
				return
			}
			if r.Method == http.MethodPut && isBudget(r.URL.Path) {
				writeProblem(w, problem(http.StatusForbidden, "sign-in-required", "Sign-in required", ProblemCodeSignInRequired,
					"Changing a budget cap needs the dashboard on localhost or behind the Forgejo sign-in. Open the dashboard on localhost, or ask the administrator to enable the sign-in."))
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}

func startsOrStopsRun(p string) bool {
	if rest, ok := strings.CutPrefix(p, "/repositories/"); ok {
		rest, ok = strings.CutSuffix(rest, "/preparation")
		return ok && strings.Count(rest, "/") == 1 // committing the preparation of a repository writes like a run
	}
	if id, ok := strings.CutPrefix(p, "/items/"); ok {
		run, isRun := strings.CutSuffix(id, "/runs")
		pull, isPull := strings.CutSuffix(id, "/pull-request") // opening a pull request writes on the forge like a run
		merge, isMerge := strings.CutSuffix(id, "/merge")      // a merge run writes on the forge like a run
		switch {
		case isPull:
			run = pull
		case isMerge:
			run = merge
		}
		return (isRun || isPull || isMerge) && run != "" && !strings.Contains(run, "/")
	}
	if id, ok := strings.CutPrefix(p, "/runs/"); ok {
		id, ok = strings.CutSuffix(id, "/cancellation")
		return ok && id != "" && !strings.Contains(id, "/")
	}
	return false
}

// isBudget reports whether p is the budget route of one project, /projects/<name>/budget.
func isBudget(p string) bool {
	name, ok := strings.CutPrefix(p, "/projects/")
	if !ok {
		return false
	}
	name, ok = strings.CutSuffix(name, "/budget")
	return ok && name != "" && !strings.Contains(name, "/")
}
