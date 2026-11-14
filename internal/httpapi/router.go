// Package httpapi is Meet's HTTP layer: the router and its handlers.
package httpapi

import (
	"context"
	"log/slog"
	"net/http"
)

type Database interface {
	Ping(ctx context.Context) error
}

func NewRouter(db Database, logger *slog.Logger) http.Handler {
	mux := http.NewServeMux()
	mux.Handle("GET /health", health(db, logger))
	return mux
}
