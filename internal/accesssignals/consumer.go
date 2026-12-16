// Package accesssignals reads the monolith's signals to forget a member's access, or a
// token, and tells the kept answers to forget them (monolith ADR 0044, 0046; Meet 0004).
package accesssignals

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"
	"uuid"

	"github.com/nikitasomik/go-meet-service/internal/meeting"
)

const (
	// A reconnect waits a random delay below a ceiling, so that the instances of Meet do
	// not all reconnect, empty their answers and ask the monolith again at once. The ceiling
	// doubles with each wait, up to the last, until a connection holds: a broker that takes
	// connections and drops them at once would otherwise empty the answers every few seconds.
	firstReconnectWithin = 5 * time.Second
	lastReconnectWithin  = time.Minute
	connectionHoldsAfter = time.Minute
)

var errConnectionLost = errors.New("the connection to the broker was lost")

// Answers are the monolith's answers Meet keeps, which a signal makes it forget.
type Answers interface {
	ForgetMember(workspaceID uuid.UUID, userID meeting.UserID)
	ForgetToken(tokenID string)
	// SignalsConnected forgets every answer kept: a signal sent while none were read is lost.
	SignalsConnected()
	SignalsLost()
}

// Broker is where the monolith sends its signals.
type Broker interface {
	// Subscribe connects with a queue of this instance's own on the signals' exchange.
	Subscribe(ctx context.Context) (Subscription, error)
}

// Subscription is one connection's queue; it holds the signals sent while it lives.
type Subscription interface {
	// Next waits for the next delivery; false once the connection is lost or ctx ends.
	Next(ctx context.Context) (Delivery, bool)
	Ack(tag uint64) error
	Close() error
}

// Delivery is a message as the broker hands it over: its type name, from the header the
// monolith names it in, and its body.
type Delivery struct {
	Tag  uint64
	Type string
	Body []byte
}

type Consumer struct {
	broker  Broker
	answers Answers
	// randomBelow draws a number in [0, n), as math/rand/v2's Int64N does.
	randomBelow func(n int64) int64
	after       func(time.Duration) <-chan time.Time
	now         func() time.Time
	logger      *slog.Logger
}

func NewConsumer(
	broker Broker,
	answers Answers,
	randomBelow func(n int64) int64,
	after func(time.Duration) <-chan time.Time,
	now func() time.Time,
	logger *slog.Logger,
) *Consumer {
	return &Consumer{broker: broker, answers: answers, randomBelow: randomBelow, after: after, now: now, logger: logger}
}

// Follow reads the signals until ctx ends, reconnecting whenever the connection is lost or
// refused, and returns once its subscription is closed.
func (c *Consumer) Follow(ctx context.Context) {
	ceiling := firstReconnectWithin
	isFirstConnection := true
	for {
		if !isFirstConnection {
			delay := time.Duration(c.randomBelow(int64(ceiling)))
			ceiling = min(2*ceiling, lastReconnectWithin)
			select {
			case <-ctx.Done():
				return
			case <-c.after(delay):
			}
		}
		isFirstConnection = false

		subscription, err := c.broker.Subscribe(ctx)
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			c.logger.WarnContext(ctx, "could not connect to the signals; answers are kept 5 minutes until they connect",
				"error", err, "retry_within", ceiling.String())
			continue
		}
		if ctx.Err() != nil {
			c.close(ctx, subscription)
			return
		}
		c.answers.SignalsConnected()
		connectedAt := c.now()
		c.logger.InfoContext(ctx, "the signals are connected; every answer kept was forgotten")

		lost := c.read(ctx, subscription)
		c.close(ctx, subscription)
		if ctx.Err() != nil {
			return
		}
		c.answers.SignalsLost()
		if !c.now().Before(connectedAt.Add(connectionHoldsAfter)) {
			ceiling = firstReconnectWithin
		}
		c.logger.WarnContext(ctx, "the signals are lost; answers are cut to 5 minutes until they are back",
			"error", lost, "retry_within", ceiling.String())
	}
}

func (c *Consumer) close(ctx context.Context, subscription Subscription) {
	if err := subscription.Close(); err != nil {
		c.logger.WarnContext(ctx, "could not close the connection to the signals", "error", err)
	}
}

// read forgets what each signal names, until the subscription is lost or ctx ends, and
// says why the subscription was lost.
func (c *Consumer) read(ctx context.Context, subscription Subscription) error {
	for {
		delivery, isDelivered := subscription.Next(ctx)
		if !isDelivered {
			return errConnectionLost
		}
		c.forget(ctx, delivery)
		if err := subscription.Ack(delivery.Tag); err != nil {
			return fmt.Errorf("acknowledge a signal: %w", err)
		}
	}
}

func (c *Consumer) forget(ctx context.Context, delivery Delivery) {
	read, err := readSignal(delivery.Type, delivery.Body)
	if err != nil {
		c.logger.WarnContext(ctx, "a signal could not be read; it forgets nothing", "type", delivery.Type, "error", err)
		return
	}
	switch read := read.(type) {
	case memberSignal:
		c.answers.ForgetMember(read.workspaceID, read.userID)
	case tokenSignal:
		c.answers.ForgetToken(read.tokenID)
	}
	c.logger.InfoContext(ctx, "a signal forgot the answers it names", "type", delivery.Type)
}
