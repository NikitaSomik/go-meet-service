// Package httpapi is Meet's HTTP layer: the router and its handlers.
package httpapi

import (
	"context"
	"log/slog"
	"net/http"

	"github.com/nikitasomik/go-meet-service/internal/accesstoken"
	"github.com/nikitasomik/go-meet-service/internal/meeting"
)

type Database interface {
	Ping(ctx context.Context) error
}

func NewRouter(
	db Database,
	tokens *accesstoken.Verifier,
	starter *meeting.Starter,
	reader *meeting.Reader,
	logger *slog.Logger,
) http.Handler {
	mux := http.NewServeMux()
	mux.Handle("GET /health", health(db, logger))

	api := &meetings{tokens: tokens, starter: starter, reader: reader, logger: logger}
	mux.Handle("POST "+meetingsPath, api.asUser(api.start))
	mux.Handle("GET "+meetingsPath+"/{id}", api.asUser(api.read))
	mux.Handle(meetingsPath, api.taking(http.MethodPost))
	mux.Handle(meetingsPath+"/{id}", api.taking(http.MethodGet))
	// Whatever else is asked under /api/ gets the API's own 404, not the mux's plain text.
	mux.HandleFunc("/api/", api.notFound)
	return mux
}
