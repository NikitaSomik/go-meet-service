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
	ender *meeting.Ender,
	webhooks *meeting.WebhookTaker,
	applicationOrigin string,
	logger *slog.Logger,
) http.Handler {
	mux := http.NewServeMux()
	mux.Handle("GET /health", health(db, logger))

	api := &meetings{tokens: tokens, starter: starter, reader: reader, joiner: joiner, ender: ender, webhooks: webhooks, logger: logger}
	fromApplication := sentFrom(applicationOrigin, logger)
	mux.Handle("POST "+meetingsPath, fromApplication(api.asUser(api.start)))
	mux.Handle("GET "+meetingsPath, api.asUser(api.list))
	mux.Handle("GET "+meetingsPath+"/{id}", api.asUser(api.read))
	mux.Handle("POST "+meetingsPath+"/{id}/join", fromApplication(api.asUser(api.join)))
	mux.Handle("POST "+meetingsPath+"/{id}/end", fromApplication(api.asUser(api.end)))
	mux.Handle(meetingsPath, api.taking(http.MethodGet, http.MethodPost))
	mux.Handle(meetingsPath+"/{id}", api.taking(http.MethodGet))
	mux.Handle(meetingsPath+"/{id}/join", api.taking(http.MethodPost))
	mux.Handle(meetingsPath+"/{id}/end", api.taking(http.MethodPost))
	// LiveKit calls this one, with no cookie and no browser: its signature is what lets it in.
	mux.HandleFunc("POST "+liveKitWebhookPath, api.liveKitWebhook)
	// Whatever else is asked under /api/ gets the API's own 404, not the mux's plain text.
	mux.HandleFunc("/api/", api.notFound)
	return mux
}
