package meeting

import (
	"context"
	"log/slog"
	"time"
)

// Rounds does, again and again and one round at a time, what no request does: it ends the
// meetings out of time and those nobody joined, and sees the tracks of recorded meetings to
// their files.
type Rounds struct {
	ender  *Ender
	tracks *TrackKeeper
	logger *slog.Logger
	woken  chan struct{}
}

func NewRounds(ender *Ender, tracks *TrackKeeper, logger *slog.Logger) *Rounds {
	return &Rounds{ender: ender, tracks: tracks, logger: logger, woken: make(chan struct{}, 1)}
}

// Wake asks for a round without waiting for the next tick. One asked for while a round
// runs comes after it, and several asked for meanwhile come as one.
func (r *Rounds) Wake() {
	select {
	case r.woken <- struct{}{}:
	default:
	}
}

// Run does a round at once, which covers what came due while Meet was down, and then one at
// every tick and whenever it is woken, until ctx is done.
func (r *Rounds) Run(ctx context.Context, ticks <-chan time.Time) {
	for {
		if err := r.ender.EndThoseOutOfTime(ctx); err != nil && ctx.Err() == nil {
			r.ender.logNotEnded(ctx, whyOutOfTime, err)
		}
		if err := r.ender.EndThoseNobodyJoined(ctx); err != nil && ctx.Err() == nil {
			r.ender.logNotEnded(ctx, whyNobodyJoined, err)
		}
		if err := r.tracks.FollowUnsettled(ctx); err != nil && ctx.Err() == nil {
			r.logger.ErrorContext(ctx, "the tracks to record were not loaded; the next round tries again", "error", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-ticks:
		case <-r.woken:
		}
	}
}
