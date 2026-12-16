package accesssignals_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"
	"uuid"

	"github.com/nikitasomik/go-meet-service/internal/accesssignals"
	"github.com/nikitasomik/go-meet-service/internal/meeting"
	"github.com/nikitasomik/go-meet-service/internal/monolithtest"
)

// The workspace, the user and the token the monolith's samples name.
const (
	samplesWorkspace = "0193f2d4-5b7a-7c3e-9a1b-2c4d6e8f0a1b"
	samplesUser      = 42
	samplesToken     = "8f3a6c1e9b2d4f70a5c8e1b3d6f9a2c4"
)

// journal is what happened to the answers and the broker, in order, so that a test sees
// what came before what.
type journal struct {
	mu      sync.Mutex
	entries []string
}

func (j *journal) write(format string, args ...any) {
	j.mu.Lock()
	defer j.mu.Unlock()
	j.entries = append(j.entries, fmt.Sprintf(format, args...))
}

func (j *journal) read() []string {
	j.mu.Lock()
	defer j.mu.Unlock()
	return slices.Clone(j.entries)
}

type fakeAnswers struct{ journal *journal }

func (a fakeAnswers) ForgetMember(workspaceID uuid.UUID, userID meeting.UserID) {
	a.journal.write("forget member %d in %s", userID, workspaceID)
}

func (a fakeAnswers) ForgetToken(tokenID string) {
	a.journal.write("forget token %s", tokenID)
}

func (a fakeAnswers) SignalsConnected() { a.journal.write("signals connected") }

func (a fakeAnswers) SignalsLost() { a.journal.write("signals lost") }

// fakeBroker answers each Subscribe with the next of its subscriptions or refusals, and,
// once it has none left, keeps the caller waiting until its context ends.
type fakeBroker struct {
	journal *journal
	mu      sync.Mutex
	answers []any
	// whileSubscribing runs inside each Subscribe that hands over a subscription.
	whileSubscribing func()
}

func (b *fakeBroker) Subscribe(ctx context.Context) (accesssignals.Subscription, error) {
	b.mu.Lock()
	if len(b.answers) == 0 {
		b.mu.Unlock()
		<-ctx.Done()
		return nil, ctx.Err()
	}
	answer := b.answers[0]
	b.answers = b.answers[1:]
	whileSubscribing := b.whileSubscribing
	b.mu.Unlock()

	if err, refused := answer.(error); refused {
		b.journal.write("subscribe refused")
		return nil, err
	}
	b.journal.write("subscribed")
	if whileSubscribing != nil {
		whileSubscribing()
	}
	return answer.(*fakeSubscription), nil
}

// fakeSubscription hands over what was sent to it, in order, and nothing once it is lost.
type fakeSubscription struct {
	journal    *journal
	deliveries chan accesssignals.Delivery
	lost       chan struct{}
	ackFails   bool
	nextTag    uint64
}

func newFakeSubscription(j *journal) *fakeSubscription {
	return &fakeSubscription{journal: j, deliveries: make(chan accesssignals.Delivery, 16), lost: make(chan struct{})}
}

func (s *fakeSubscription) send(signal string, body []byte) {
	s.nextTag++
	s.deliveries <- accesssignals.Delivery{Tag: s.nextTag, Type: signal, Body: body}
}

func (s *fakeSubscription) lose() { close(s.lost) }

func (s *fakeSubscription) Next(ctx context.Context) (accesssignals.Delivery, bool) {
	select {
	case <-s.lost:
		return accesssignals.Delivery{}, false
	default:
	}
	select {
	case delivery := <-s.deliveries:
		s.journal.write("delivered %d", delivery.Tag)
		return delivery, true
	case <-s.lost:
		return accesssignals.Delivery{}, false
	case <-ctx.Done():
		return accesssignals.Delivery{}, false
	}
}

func (s *fakeSubscription) Ack(tag uint64) error {
	if s.ackFails {
		return errors.New("the channel is closed")
	}
	s.journal.write("acked %d", tag)
	return nil
}

func (s *fakeSubscription) Close() error {
	s.journal.write("closed")
	return nil
}

// delays records the ceilings the consumer draws its delays below, and the delays it waits.
type delays struct {
	mu       sync.Mutex
	ceilings []time.Duration
	waited   []time.Duration
	draw     func(n int64) int64
	never    bool
}

func (d *delays) randomBelow(n int64) int64 {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.ceilings = append(d.ceilings, time.Duration(n))
	return d.draw(n)
}

func (d *delays) after(delay time.Duration) <-chan time.Time {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.waited = append(d.waited, delay)
	passed := make(chan time.Time, 1)
	if !d.never {
		passed <- time.Time{}
	}
	return passed
}

func (d *delays) read() (ceilings, waited []time.Duration) {
	d.mu.Lock()
	defer d.mu.Unlock()
	return slices.Clone(d.ceilings), slices.Clone(d.waited)
}

func theLargest(n int64) int64 { return n - 1 }

type lockedBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *lockedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

type clock struct {
	mu  sync.Mutex
	now time.Time
}

func (c *clock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *clock) passes(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(d)
}

type stand struct {
	journal *journal
	broker  *fakeBroker
	delays  *delays
	clock   *clock
	logs    *lockedBuffer
	// stopping ends the consumer's context, without waiting for it.
	stopping context.CancelFunc
}

func newStand() *stand {
	j := &journal{}
	return &stand{
		journal: j,
		broker:  &fakeBroker{journal: j},
		delays:  &delays{draw: theLargest},
		clock:   &clock{now: time.Date(2126, time.November, 14, 10, 0, 0, 0, time.UTC)},
		logs:    &lockedBuffer{},
	}
}

func (s *stand) newSubscription() *fakeSubscription {
	return newFakeSubscription(s.journal)
}

// brokerAnswers makes the broker answer the consumer's subscribes, in order, with these
// subscriptions and refusals.
func (s *stand) brokerAnswers(answers ...any) {
	s.broker.mu.Lock()
	defer s.broker.mu.Unlock()
	s.broker.answers = append(s.broker.answers, answers...)
}

// follow runs the consumer until the returned stop, which waits for it to return.
func (s *stand) follow(t *testing.T) (stop func()) {
	t.Helper()

	consumer := accesssignals.NewConsumer(
		s.broker,
		fakeAnswers{journal: s.journal},
		s.delays.randomBelow,
		s.delays.after,
		s.clock.Now,
		slog.New(slog.NewJSONHandler(s.logs, nil)),
	)
	ctx, cancel := context.WithCancel(t.Context())
	s.stopping = cancel
	followed := make(chan struct{})
	go func() {
		defer close(followed)
		consumer.Follow(ctx)
	}()
	return func() {
		cancel()
		<-followed
	}
}

func assertJournal(t *testing.T, got, want []string) {
	t.Helper()

	if !slices.Equal(got, want) {
		t.Errorf("got\n  %s\nwant\n  %s", strings.Join(got, "\n  "), strings.Join(want, "\n  "))
	}
}

func TestASignalForgetsWhatItNamesAndIsAcknowledgedAfterIt(t *testing.T) {
	t.Parallel()

	cases := map[string]struct {
		signal monolithtest.Signal
		body   func(t *testing.T) []byte
		forget string
	}{
		"a membership that ended": {
			monolithtest.MembershipEnded,
			func(t *testing.T) []byte { t.Helper(); return monolithtest.SignalOf(t, monolithtest.MembershipEnded) },
			fmt.Sprintf("forget member %d in %s", samplesUser, samplesWorkspace),
		},
		"the permissions of a member that changed": {
			monolithtest.MemberPermissionsChanged,
			func(t *testing.T) []byte {
				t.Helper()
				return monolithtest.SignalOf(t, monolithtest.MemberPermissionsChanged)
			},
			fmt.Sprintf("forget member %d in %s", samplesUser, samplesWorkspace),
		},
		"another member in another workspace": {
			monolithtest.MembershipEnded,
			func(t *testing.T) []byte {
				t.Helper()
				return monolithtest.ReplacedInSignal(t, monolithtest.MembershipEnded, map[string]any{
					"workspace_id": "0193f2d4-0000-7c3e-9a1b-2c4d6e8f0a1b", "user_id": 7,
				})
			},
			"forget member 7 in 0193f2d4-0000-7c3e-9a1b-2c4d6e8f0a1b",
		},
		"a token logged out": {
			monolithtest.LoggedOut,
			func(t *testing.T) []byte { t.Helper(); return monolithtest.SignalOf(t, monolithtest.LoggedOut) },
			"forget token " + samplesToken,
		},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				s := newStand()
				subscription := s.newSubscription()
				s.brokerAnswers(subscription)
				stop := s.follow(t)
				synctest.Wait()

				subscription.send(string(c.signal), c.body(t))
				synctest.Wait()
				stop()

				assertJournal(t, s.journal.read(), []string{
					"subscribed", "signals connected", "delivered 1", c.forget, "acked 1", "closed",
				})
			})
		})
	}
}

func TestAFieldTheConsumerDoesNotKnowIsIgnored(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		var body map[string]any
		if err := json.Unmarshal(monolithtest.SignalOf(t, monolithtest.MembershipEnded), &body); err != nil {
			t.Fatalf("decode the sample: %v", err)
		}
		body["reason"] = "left"
		withAField, err := json.Marshal(body)
		if err != nil {
			t.Fatalf("encode the body: %v", err)
		}
		s := newStand()
		subscription := s.newSubscription()
		s.brokerAnswers(subscription)
		subscription.send(string(monolithtest.MembershipEnded), withAField)
		stop := s.follow(t)
		synctest.Wait()
		stop()

		if !slices.Contains(s.journal.read(), fmt.Sprintf("forget member %d in %s", samplesUser, samplesWorkspace)) {
			t.Errorf("got %v, want the member forgotten", s.journal.read())
		}
	})
}

func TestTheSameSignalTwiceIsForgottenAndAcknowledgedTwice(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		s := newStand()
		subscription := s.newSubscription()
		s.brokerAnswers(subscription)
		for range 2 {
			subscription.send(string(monolithtest.LoggedOut), monolithtest.SignalOf(t, monolithtest.LoggedOut))
		}
		stop := s.follow(t)
		synctest.Wait()
		stop()

		assertJournal(t, s.journal.read(), []string{
			"subscribed", "signals connected",
			"delivered 1", "forget token " + samplesToken, "acked 1",
			"delivered 2", "forget token " + samplesToken, "acked 2",
			"closed",
		})
	})
}

func TestAMessageThatCannotBeReadIsLoggedAcknowledgedAndForgetsNothing(t *testing.T) {
	t.Parallel()

	membership := string(monolithtest.MembershipEnded)
	loggedOut := string(monolithtest.LoggedOut)
	cases := map[string]struct {
		signal string
		body   string
	}{
		"a type Meet does not read":       {"workspace.plan_changed", `{"workspace_id": "` + samplesWorkspace + `"}`},
		"no type":                         {"", `{"workspace_id": "` + samplesWorkspace + `", "user_id": 42}`},
		"a body that is not JSON":         {membership, `{"workspace_id": `},
		"a body that is a list":           {membership, `[]`},
		"a body that is null":             {membership, `null`},
		"two bodies":                      {membership, `{"workspace_id": "` + samplesWorkspace + `", "user_id": 42} {}`},
		"no workspace":                    {membership, `{"user_id": 42}`},
		"no user":                         {membership, `{"workspace_id": "` + samplesWorkspace + `"}`},
		"a workspace that is not an id":   {membership, `{"workspace_id": "MÜLLER", "user_id": 42}`},
		"a workspace that is a number":    {membership, `{"workspace_id": 42, "user_id": 42}`},
		"a user as a string":              {membership, `{"workspace_id": "` + samplesWorkspace + `", "user_id": "42"}`},
		"a user with a fraction":          {membership, `{"workspace_id": "` + samplesWorkspace + `", "user_id": 4.2}`},
		"user zero":                       {membership, `{"workspace_id": "` + samplesWorkspace + `", "user_id": 0}`},
		"a negative user":                 {membership, `{"workspace_id": "` + samplesWorkspace + `", "user_id": -42}`},
		"a user that is null":             {membership, `{"workspace_id": "` + samplesWorkspace + `", "user_id": null}`},
		"a logout without its token":      {loggedOut, `{}`},
		"a logout with an empty token":    {loggedOut, `{"jti": ""}`},
		"a logout with a number":          {loggedOut, `{"jti": 42}`},
		"a logout with a membership body": {loggedOut, `{"workspace_id": "` + samplesWorkspace + `", "user_id": 42}`},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				s := newStand()
				subscription := s.newSubscription()
				s.brokerAnswers(subscription)
				subscription.send(c.signal, []byte(c.body))
				subscription.send(loggedOut, monolithtest.SignalOf(t, monolithtest.LoggedOut))
				stop := s.follow(t)
				synctest.Wait()
				stop()

				assertJournal(t, s.journal.read(), []string{
					"subscribed", "signals connected",
					"delivered 1", "acked 1",
					"delivered 2", "forget token " + samplesToken, "acked 2",
					"closed",
				})
				if !strings.Contains(s.logs.String(), "a signal could not be read") {
					t.Errorf("got the logs %s, want the message that could not be read logged", s.logs)
				}
			})
		})
	}
}

func TestANewConnectionForgetsEveryAnswerBeforeTheFirstSignal(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		s := newStand()
		subscription := s.newSubscription()
		s.brokerAnswers(subscription)
		subscription.send(string(monolithtest.LoggedOut), monolithtest.SignalOf(t, monolithtest.LoggedOut))
		stop := s.follow(t)
		synctest.Wait()
		stop()

		assertJournal(t, s.journal.read(), []string{
			"subscribed", "signals connected", "delivered 1", "forget token " + samplesToken, "acked 1", "closed",
		})
	})
}

func TestTheFirstConnectionIsNotDelayed(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		s := newStand()
		subscription := s.newSubscription()
		s.brokerAnswers(subscription)
		stop := s.follow(t)
		synctest.Wait()
		stop()

		if _, waited := s.delays.read(); len(waited) != 0 {
			t.Errorf("waited %v before the first connection, want no wait", waited)
		}
		assertJournal(t, s.journal.read(), []string{"subscribed", "signals connected", "closed"})
	})
}

func TestALostConnectionCutsTheAnswersAndReconnectsAfterARandomDelay(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		s := newStand()
		first, second := s.newSubscription(), s.newSubscription()
		s.brokerAnswers(first, second)
		stop := s.follow(t)
		synctest.Wait()

		first.lose()
		synctest.Wait()
		second.send(string(monolithtest.LoggedOut), monolithtest.SignalOf(t, monolithtest.LoggedOut))
		synctest.Wait()
		stop()

		assertJournal(t, s.journal.read(), []string{
			"subscribed", "signals connected", "closed", "signals lost",
			"subscribed", "signals connected", "delivered 1", "forget token " + samplesToken, "acked 1", "closed",
		})
		ceilings, waited := s.delays.read()
		if !slices.Equal(ceilings, []time.Duration{5 * time.Second}) || !slices.Equal(waited, []time.Duration{5*time.Second - 1}) {
			t.Errorf("drew below %v and waited %v, want below 5s and 5s less a nanosecond", ceilings, waited)
		}
		if !strings.Contains(s.logs.String(), "the signals are lost") {
			t.Errorf("got the logs %s, want the loss logged", s.logs)
		}
	})
}

func TestAnAcknowledgementThatFailsIsALostConnection(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		s := newStand()
		first, second := s.newSubscription(), s.newSubscription()
		s.brokerAnswers(first, second)
		first.ackFails = true
		first.send(string(monolithtest.LoggedOut), monolithtest.SignalOf(t, monolithtest.LoggedOut))
		stop := s.follow(t)
		synctest.Wait()
		stop()

		assertJournal(t, s.journal.read(), []string{
			"subscribed", "signals connected", "delivered 1", "forget token " + samplesToken, "closed", "signals lost",
			"subscribed", "signals connected", "closed",
		})
	})
}

func TestTheDelayBeforeAReconnectIsDrawnBelowACeilingThatDoublesUntilAConnectionHoldsUpToAMinute(t *testing.T) {
	t.Parallel()

	refused := errors.New("connection refused")
	cases := map[string]struct {
		draw   func(n int64) int64
		waited []time.Duration
	}{
		"the largest delay drawn": {theLargest, []time.Duration{
			5*time.Second - 1, 10*time.Second - 1, 20*time.Second - 1, 40*time.Second - 1,
			time.Minute - 1, time.Minute - 1, time.Minute - 1,
		}},
		"no delay drawn": {func(int64) int64 { return 0 }, []time.Duration{0, 0, 0, 0, 0, 0, 0}},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				s := newStand()
				first, second := s.newSubscription(), s.newSubscription()
				s.brokerAnswers(first, refused, refused, refused, refused, refused, second)
				s.delays.draw = c.draw
				first.lose()
				second.lose()
				stop := s.follow(t)
				synctest.Wait()
				stop()

				ceilings, waited := s.delays.read()
				wantCeilings := []time.Duration{
					5 * time.Second, 10 * time.Second, 20 * time.Second, 40 * time.Second,
					time.Minute, time.Minute, time.Minute,
				}
				if !slices.Equal(ceilings, wantCeilings) {
					t.Errorf("drew below %v, want below %v", ceilings, wantCeilings)
				}
				if !slices.Equal(waited, c.waited) {
					t.Errorf("waited %v, want %v", waited, c.waited)
				}
				if !strings.Contains(s.logs.String(), "could not connect to the signals") {
					t.Errorf("got the logs %s, want the refusal logged", s.logs)
				}
			})
		})
	}
}

func TestTheCeilingGoesBackToFiveSecondsOnceAConnectionHeldAMinute(t *testing.T) {
	t.Parallel()

	cases := map[string]struct {
		held        time.Duration
		nextCeiling time.Duration
	}{
		"lost just short of a minute": {held: time.Minute - time.Nanosecond, nextCeiling: 20 * time.Second},
		"lost after a minute":         {held: time.Minute, nextCeiling: 5 * time.Second},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				s := newStand()
				first, held := s.newSubscription(), s.newSubscription()
				first.lose()
				s.brokerAnswers(first, errors.New("connection refused"), held)
				stop := s.follow(t)
				synctest.Wait()

				s.clock.passes(c.held)
				held.lose()
				synctest.Wait()
				stop()

				ceilings, _ := s.delays.read()
				want := []time.Duration{5 * time.Second, 10 * time.Second, c.nextCeiling}
				if !slices.Equal(ceilings, want) {
					t.Errorf("drew below %v, want below %v", ceilings, want)
				}
			})
		})
	}
}

func TestAConnectionOpenedAsTheConsumerStopsIsClosed(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		s := newStand()
		s.brokerAnswers(s.newSubscription())
		s.broker.whileSubscribing = func() { s.stopping() }
		stop := s.follow(t)
		synctest.Wait()
		stop()

		assertJournal(t, s.journal.read(), []string{"subscribed", "closed"})
	})
}

func TestARefusalAtStartIsRetriedAfterADelay(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		s := newStand()
		subscription := s.newSubscription()
		s.brokerAnswers(errors.New("connection refused"), subscription)
		stop := s.follow(t)
		synctest.Wait()
		stop()

		assertJournal(t, s.journal.read(), []string{"subscribe refused", "subscribed", "signals connected", "closed"})
		if ceilings, _ := s.delays.read(); !slices.Equal(ceilings, []time.Duration{5 * time.Second}) {
			t.Errorf("drew below %v, want below 5s", ceilings)
		}
	})
}

func TestStoppingEndsTheConsumerWhereverItWaits(t *testing.T) {
	t.Parallel()

	cases := map[string]struct {
		stand func() *stand
		want  []string
	}{
		"reading": {
			func() *stand {
				s := newStand()
				subscription := s.newSubscription()
				s.brokerAnswers(subscription)
				return s
			},
			[]string{"subscribed", "signals connected", "closed"},
		},
		"connecting": {
			newStand,
			nil,
		},
		"waiting to reconnect": {
			func() *stand {
				s := newStand()
				s.brokerAnswers(errors.New("connection refused"))
				s.delays.never = true
				return s
			},
			[]string{"subscribe refused"},
		},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				s := c.stand()
				stop := s.follow(t)
				synctest.Wait()

				stop()

				assertJournal(t, s.journal.read(), c.want)
			})
		})
	}
}
