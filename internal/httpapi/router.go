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
	joiner *meeting.Joiner,
	logger *slog.Logger,
) http.Handler {
	mux := http.NewServeMux()
	mux.Handle("GET /health", health(db, logger))

	api := &meetings{tokens: tokens, starter: starter, reader: reader, joiner: joiner, logger: logger}
	mux.Handle("POST "+meetingsPath, api.asUser(api.start))
	mux.Handle("GET "+meetingsPath+"/{id}", api.asUser(api.read))
	mux.Handle("POST "+meetingsPath+"/{id}/join", api.asUser(api.join))
	mux.Handle(meetingsPath, api.taking(http.MethodPost))
	mux.Handle(meetingsPath+"/{id}", api.taking(http.MethodGet))
	mux.Handle(meetingsPath+"/{id}/join", api.taking(http.MethodPost))
	// Whatever else is asked under /api/ gets the API's own 404, not the mux's plain text.
	mux.HandleFunc("/api/", api.notFound)
	return mux
}
