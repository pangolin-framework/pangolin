// Package http provides HTTP middleware extracting X-Lock-Token into the
// package-private objectlocking ambient slot.
package http

import (
	"net/http"

	"github.com/pangolin-framework/pangolin/modules/objectlocking"
)

// Middleware extracts X-Lock-Token (if present) and attaches it via objectlocking.WithToken.
func Middleware() func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if tok := r.Header.Get(objectlocking.HeaderLockToken); tok != "" {
				r = r.WithContext(objectlocking.WithToken(r.Context(), tok))
			}
			next.ServeHTTP(w, r)
		})
	}
}
