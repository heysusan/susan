package main

import (
	"crypto/subtle"
	"net/http"
	"strings"

	"github.com/gplanchat/susan/internal/projects/ui/httpapi"
)

// clientToken is the token that susan presents to the dashboard (design D4).
type clientToken []byte

// Valid compares the presented token in constant time; an empty token never passes.
func (t clientToken) Valid(presented string) bool {
	return len(t) > 0 && subtle.ConstantTimeCompare(t, []byte(presented)) == 1
}

// clientAuth lets through only the requests that carry the client token in an Authorization: Bearer header.
func clientAuth(token clientToken, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		presented, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
		if !ok || !token.Valid(presented) {
			writeProblem(w, http.StatusUnauthorized, "unauthorized", httpapi.ClientTokenTitle, httpapi.ClientTokenDetail)
			return
		}
		next.ServeHTTP(w, r)
	})
}
