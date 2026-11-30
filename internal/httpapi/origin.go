package httpapi

import (
	"log/slog"
	"net/http"
)

// sentFrom refuses a browser's request sent by a page of another origin than the
// application's, against cross-site request forgery, as a defence beside the cookie's
// SameSite=Strict. A request without Origin is let through: browsers send it with every
// cross-origin POST, and what does not send it is no browser that carries the cookie
// across sites.
func sentFrom(applicationOrigin string, logger *slog.Logger) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			origin, isSent := r.Header["Origin"]
			if isSent && (len(origin) != 1 || origin[0] != applicationOrigin) {
				refuse(w, r, logger, errForeignOrigin)
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}
