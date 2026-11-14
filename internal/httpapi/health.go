package httpapi

import (
	"context"
	"log/slog"
	"net/http"
	"time"
)

// A database that accepts the connection and then says nothing must not hold the probe
// open: whoever asks for /health has a timeout of its own.
const databaseAnswersWithin = 2 * time.Second

func health(db Database, logger *slog.Logger) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), databaseAnswersWithin)
		defer cancel()

		if err := db.Ping(ctx); err != nil {
			logger.WarnContext(r.Context(), "health: the database does not answer", "error", err)
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		w.WriteHeader(http.StatusOK)
	})
}
