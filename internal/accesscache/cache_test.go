package accesscache

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"
	"testing"
	"testing/synctest"
	"time"
	"uuid"

	"github.com/nikitasomik/go-meet-service/internal/meeting"
)

const (
	owner  = meeting.UserID(7)
	viewer = meeting.UserID(8)
)

func ownersAccess() meeting.MemberAccess {
	return meeting.MemberAccess{
		Permissions: []meeting.Permission{meeting.PermissionView, meeting.PermissionHostMeetings},
		Limits:      &meeting.Limits{Participants: 10, Minutes: 120},
	}
}

func viewersAccess() meeting.MemberAccess {
	return meeting.MemberAccess{Permissions: []meeting.Permission{meeting.PermissionView}}
}

func newWorkspaceID() uuid.UUID {
	return uuid.NewV7()
}

func tenOClock() time.Time {
	return time.Date(2126, time.November, 14, 10, 0, 0, 0, time.UTC)
}

// tokenOf is the user's access token as the monolith issues one at ten o'clock: good for
// fifteen minutes, longer than any answer is kept.
func tokenOf(userID meeting.UserID) meeting.AccessToken {
	return tokenExpiringAt(userID, tenOClock().Add(15*time.Minute))
}

func tokenExpiringAt(userID meeting.UserID, expiresAt time.Time) meeting.AccessToken {
	return meeting.AccessToken{
		Raw:       fmt.Sprintf("the access token of user %d until %s", userID, expiresAt.Format(time.RFC3339Nano)),
		ID:        fmt.Sprintf("the id of the token of user %d until %s", userID, expiresAt.Format(time.RFC3339Nano)),
		UserID:    userID,
		ExpiresAt: expiresAt,
	}
}

// tokenOnASecondDeviceOf is another token of the user, issued at the same time on another
// device.
func tokenOnASecondDeviceOf(userID meeting.UserID) meeting.AccessToken {
	token := tokenOf(userID)
	token.Raw += " on a second device"
	token.ID += " on a second device"
	return token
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

// fakeMonolith answers for the user a token names, as the monolith does, that they are not
// a member until told otherwise. It counts its calls by token and, while held, keeps every
// call waiting until it is released or its context ends.
type fakeMonolith struct {
	mu      sync.Mutex
	members map[memberIn]meeting.MemberAccess
	refused map[string]bool
	failing bool
	held    chan struct{}
	calls   map[askedWith]int
}

type memberIn struct {
	workspaceID uuid.UUID
	userID      meeting.UserID
}

type askedWith struct {
	workspaceID uuid.UUID
	token       string
}

func newFakeMonolith() *fakeMonolith {
	return &fakeMonolith{
		members: map[memberIn]meeting.MemberAccess{},
		refused: map[string]bool{},
		calls:   map[askedWith]int{},
	}
}

func (f *fakeMonolith) OfMember(ctx context.Context, workspaceID uuid.UUID, token meeting.AccessToken) (meeting.MemberAccess, error) {
	f.mu.Lock()
	f.calls[askedWith{workspaceID: workspaceID, token: token.Raw}]++
	held := f.held
	f.mu.Unlock()

	if held != nil {
		select {
		case <-held:
		case <-ctx.Done():
			return meeting.MemberAccess{}, f.unknown(workspaceID, token, ctx.Err())
		}
	}

	f.mu.Lock()
	defer f.mu.Unlock()
	if f.failing {
		return meeting.MemberAccess{}, f.unknown(workspaceID, token, errors.New("answered 500"))
	}
	if f.refused[token.Raw] {
		return meeting.MemberAccess{}, meeting.ErrAccessTokenRefused
	}
	return f.members[memberIn{workspaceID: workspaceID, userID: token.UserID}], nil
}

func (f *fakeMonolith) unknown(workspaceID uuid.UUID, token meeting.AccessToken, cause error) error {
	return &meeting.AccessUnknownError{WorkspaceID: workspaceID, UserID: token.UserID, Cause: cause}
}

func (f *fakeMonolith) memberHas(workspaceID uuid.UUID, userID meeting.UserID, access meeting.MemberAccess) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.members[memberIn{workspaceID: workspaceID, userID: userID}] = access
}

// refuses makes the fake answer for the token as the monolith does for one logged out.
func (f *fakeMonolith) refuses(token meeting.AccessToken) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.refused[token.Raw] = true
}

func (f *fakeMonolith) fails(failing bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.failing = failing
}

// holdsCalls keeps every call from now on waiting until the returned release is called.
func (f *fakeMonolith) holdsCalls() (release func()) {
	held := make(chan struct{})
	f.mu.Lock()
	defer f.mu.Unlock()
	f.held = held
	return func() { close(held) }
}

func (f *fakeMonolith) timesAskedFor(workspaceID uuid.UUID, token meeting.AccessToken) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls[askedWith{workspaceID: workspaceID, token: token.Raw}]
}

type stand struct {
	cache    *Cache
	monolith *fakeMonolith
	clock    *clock
}

func newStand() *stand {
	monolith := newFakeMonolith()
	clock := &clock{now: tenOClock()}
	return &stand{cache: New(monolith, clock.Now), monolith: monolith, clock: clock}
}

func (s *stand) mustGetAccess(t *testing.T, workspaceID uuid.UUID, token meeting.AccessToken) meeting.MemberAccess {
	t.Helper()

	access, err := s.cache.OfMember(t.Context(), workspaceID, token)
	if err != nil {
		t.Fatalf("OfMember: %v", err)
	}
	return access
}

func assertAccess(t *testing.T, got, want meeting.MemberAccess) {
	t.Helper()

	if !slices.Equal(got.Permissions, want.Permissions) {
		t.Errorf("got permissions %v, want %v", got.Permissions, want.Permissions)
	}
	switch {
	case got.Limits == nil && want.Limits == nil:
	case got.Limits == nil || want.Limits == nil || *got.Limits != *want.Limits:
		t.Errorf("got limits %v, want %v", got.Limits, want.Limits)
	}
}

func assertTimesAsked(t *testing.T, s *stand, workspaceID uuid.UUID, token meeting.AccessToken, want int) {
	t.Helper()

	if got := s.monolith.timesAskedFor(workspaceID, token); got != want {
		t.Errorf("the monolith was asked %d times, want %d", got, want)
	}
}

func TestTheAccessOfAMemberIsKeptFiveMinutes(t *testing.T) {
	t.Parallel()

	cases := map[string]struct {
		later      time.Duration
		timesAsked int
	}{
		"at once":                      {later: 0, timesAsked: 1},
		"just short of five minutes":   {later: 5*time.Minute - time.Nanosecond, timesAsked: 1},
		"five minutes later":           {later: 5 * time.Minute, timesAsked: 2},
		"more than five minutes later": {later: 6 * time.Minute, timesAsked: 2},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s := newStand()
			workspaceID := newWorkspaceID()
			s.monolith.memberHas(workspaceID, owner, ownersAccess())
			s.mustGetAccess(t, workspaceID, tokenOf(owner))

			s.clock.passes(c.later)
			got := s.mustGetAccess(t, workspaceID, tokenOf(owner))

			assertAccess(t, got, ownersAccess())
			assertTimesAsked(t, s, workspaceID, tokenOf(owner), c.timesAsked)
		})
	}
}

func TestARefusalIsKeptThirtySeconds(t *testing.T) {
	t.Parallel()

	cases := map[string]struct {
		later      time.Duration
		timesAsked int
	}{
		"at once":                      {later: 0, timesAsked: 1},
		"just short of thirty seconds": {later: 30*time.Second - time.Nanosecond, timesAsked: 1},
		"thirty seconds later":         {later: 30 * time.Second, timesAsked: 2},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s := newStand()
			workspaceID := newWorkspaceID()
			s.mustGetAccess(t, workspaceID, tokenOf(owner))

			s.clock.passes(c.later)
			got := s.mustGetAccess(t, workspaceID, tokenOf(owner))

			if got.IsOfAMember() {
				t.Errorf("got the access of a member %v, want a refusal", got)
			}
			assertTimesAsked(t, s, workspaceID, tokenOf(owner), c.timesAsked)
		})
	}
}

func TestARefusalForAnIDNoWorkspaceOfTheMonolithCanHaveIsNotKept(t *testing.T) {
	t.Parallel()
	s := newStand()
	notAWorkspacesID := uuid.NewV4()

	for range 2 {
		if got := s.mustGetAccess(t, notAWorkspacesID, tokenOf(owner)); got.IsOfAMember() {
			t.Errorf("got the access of a member %v, want a refusal", got)
		}
	}

	assertTimesAsked(t, s, notAWorkspacesID, tokenOf(owner), 2)
}

func TestAnAnswerChangedByOneRequestIsNotChangedForTheNext(t *testing.T) {
	t.Parallel()
	s := newStand()
	workspaceID := newWorkspaceID()
	s.monolith.memberHas(workspaceID, owner, ownersAccess())

	for range 2 {
		kept := s.mustGetAccess(t, workspaceID, tokenOf(owner))
		kept.Permissions[0] = meeting.PermissionHostMeetings
		kept.Limits.Participants = 1000
	}

	assertAccess(t, s.mustGetAccess(t, workspaceID, tokenOf(owner)), ownersAccess())
	assertTimesAsked(t, s, workspaceID, tokenOf(owner), 1)
}

func TestATokenIsAskedForInEachWorkspaceAndAWorkspaceForEachToken(t *testing.T) {
	t.Parallel()
	s := newStand()
	oneWorkspace, otherWorkspace := newWorkspaceID(), newWorkspaceID()
	s.monolith.memberHas(oneWorkspace, owner, ownersAccess())
	s.monolith.memberHas(oneWorkspace, viewer, viewersAccess())
	s.monolith.memberHas(otherWorkspace, owner, viewersAccess())

	for range 2 {
		assertAccess(t, s.mustGetAccess(t, oneWorkspace, tokenOf(owner)), ownersAccess())
		assertAccess(t, s.mustGetAccess(t, oneWorkspace, tokenOf(viewer)), viewersAccess())
		assertAccess(t, s.mustGetAccess(t, otherWorkspace, tokenOf(owner)), viewersAccess())
	}

	assertTimesAsked(t, s, oneWorkspace, tokenOf(owner), 1)
	assertTimesAsked(t, s, oneWorkspace, tokenOf(viewer), 1)
	assertTimesAsked(t, s, otherWorkspace, tokenOf(owner), 1)
}

func TestEachTokenOfAMemberIsAskedForOnItsOwn(t *testing.T) {
	t.Parallel()
	s := newStand()
	workspaceID := newWorkspaceID()
	s.monolith.memberHas(workspaceID, owner, ownersAccess())
	onePhone, oneLaptop := tokenOf(owner), tokenOnASecondDeviceOf(owner)

	for range 2 {
		assertAccess(t, s.mustGetAccess(t, workspaceID, onePhone), ownersAccess())
		assertAccess(t, s.mustGetAccess(t, workspaceID, oneLaptop), ownersAccess())
	}

	assertTimesAsked(t, s, workspaceID, onePhone, 1)
	assertTimesAsked(t, s, workspaceID, oneLaptop, 1)
}

func TestAnAnswerIsNotKeptPastItsTokensExpiry(t *testing.T) {
	t.Parallel()

	cases := map[string]struct {
		member     bool
		expiresIn  time.Duration
		later      time.Duration
		timesAsked int
	}{
		"a member's access, just short of the token's expiry": {member: true, expiresIn: 2 * time.Minute, later: 2*time.Minute - time.Nanosecond, timesAsked: 1},
		"a member's access, at the token's expiry":            {member: true, expiresIn: 2 * time.Minute, later: 2 * time.Minute, timesAsked: 2},
		"a refusal, just short of the token's expiry":         {expiresIn: 10 * time.Second, later: 10*time.Second - time.Nanosecond, timesAsked: 1},
		"a refusal, at the token's expiry":                    {expiresIn: 10 * time.Second, later: 10 * time.Second, timesAsked: 2},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s := newStand()
			workspaceID := newWorkspaceID()
			if c.member {
				s.monolith.memberHas(workspaceID, owner, ownersAccess())
			}
			token := tokenExpiringAt(owner, tenOClock().Add(c.expiresIn))
			s.mustGetAccess(t, workspaceID, token)

			s.clock.passes(c.later)
			s.mustGetAccess(t, workspaceID, token)

			assertTimesAsked(t, s, workspaceID, token, c.timesAsked)
		})
	}
}

func TestATokenTheMonolithRefusesIsRefusedAndNothingIsKept(t *testing.T) {
	t.Parallel()
	s := newStand()
	workspaceID := newWorkspaceID()
	s.monolith.memberHas(workspaceID, owner, ownersAccess())
	loggedOut := tokenOf(owner)
	s.monolith.refuses(loggedOut)

	for range 2 {
		if _, err := s.cache.OfMember(t.Context(), workspaceID, loggedOut); !errors.Is(err, meeting.ErrAccessTokenRefused) {
			t.Errorf("got %v, want meeting.ErrAccessTokenRefused", err)
		}
	}

	assertTimesAsked(t, s, workspaceID, loggedOut, 2)
}

func TestAnAnswerTheMonolithDidNotGiveIsNotKept(t *testing.T) {
	t.Parallel()
	s := newStand()
	workspaceID := newWorkspaceID()
	s.monolith.memberHas(workspaceID, owner, ownersAccess())
	s.monolith.fails(true)

	_, err := s.cache.OfMember(t.Context(), workspaceID, tokenOf(owner))
	if !errors.Is(err, meeting.ErrAccessUnknown) {
		t.Fatalf("got %v, want meeting.ErrAccessUnknown", err)
	}

	s.monolith.fails(false)
	got := s.mustGetAccess(t, workspaceID, tokenOf(owner))

	assertAccess(t, got, ownersAccess())
	assertTimesAsked(t, s, workspaceID, tokenOf(owner), 2)
}

func TestAKeptAnswerServesWhileTheMonolithFailsUntilItExpires(t *testing.T) {
	t.Parallel()
	s := newStand()
	workspaceID := newWorkspaceID()
	s.monolith.memberHas(workspaceID, owner, ownersAccess())
	s.mustGetAccess(t, workspaceID, tokenOf(owner))
	s.monolith.fails(true)

	s.clock.passes(4 * time.Minute)
	assertAccess(t, s.mustGetAccess(t, workspaceID, tokenOf(owner)), ownersAccess())

	s.clock.passes(time.Minute)
	if _, err := s.cache.OfMember(t.Context(), workspaceID, tokenOf(owner)); !errors.Is(err, meeting.ErrAccessUnknown) {
		t.Errorf("got %v once the answer expired, want meeting.ErrAccessUnknown", err)
	}
}

type result struct {
	access meeting.MemberAccess
	err    error
}

// askAtOnce asks with each token in the workspace from a goroutine of its own and returns
// where each answer arrives.
func (s *stand) askAtOnce(ctx context.Context, workspaceID uuid.UUID, tokens ...meeting.AccessToken) []chan result {
	answers := make([]chan result, 0, len(tokens))
	for _, token := range tokens {
		answer := make(chan result, 1)
		answers = append(answers, answer)
		go func() {
			access, err := s.cache.OfMember(ctx, workspaceID, token)
			answer <- result{access: access, err: err}
		}()
	}
	return answers
}

func TestMissesAtOnceForOneMemberMakeOneCallAndAllGetItsAnswer(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		s := newStand()
		workspaceID := newWorkspaceID()
		s.monolith.memberHas(workspaceID, owner, ownersAccess())
		release := s.monolith.holdsCalls()

		answers := s.askAtOnce(t.Context(), workspaceID, tokenOf(owner), tokenOf(owner), tokenOf(owner))
		synctest.Wait()
		assertTimesAsked(t, s, workspaceID, tokenOf(owner), 1)
		release()

		for _, answer := range answers {
			got := <-answer
			if got.err != nil {
				t.Fatalf("OfMember: %v", got.err)
			}
			assertAccess(t, got.access, ownersAccess())
		}
		assertTimesAsked(t, s, workspaceID, tokenOf(owner), 1)
	})
}

func TestMissesAtOnceForOneMemberAllFailWhenItsCallFails(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		s := newStand()
		workspaceID := newWorkspaceID()
		s.monolith.memberHas(workspaceID, owner, ownersAccess())
		s.monolith.fails(true)
		release := s.monolith.holdsCalls()

		answers := s.askAtOnce(t.Context(), workspaceID, tokenOf(owner), tokenOf(owner), tokenOf(owner))
		synctest.Wait()
		release()

		for _, answer := range answers {
			if got := <-answer; !errors.Is(got.err, meeting.ErrAccessUnknown) {
				t.Errorf("got %v, want meeting.ErrAccessUnknown", got.err)
			}
		}
		assertTimesAsked(t, s, workspaceID, tokenOf(owner), 1)
	})
}

func TestMissesAtOnceForTwoMembersMakeTwoCalls(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		s := newStand()
		workspaceID := newWorkspaceID()
		s.monolith.memberHas(workspaceID, owner, ownersAccess())
		s.monolith.memberHas(workspaceID, viewer, viewersAccess())
		release := s.monolith.holdsCalls()

		answers := s.askAtOnce(t.Context(), workspaceID, tokenOf(owner), tokenOf(viewer))
		synctest.Wait()
		assertTimesAsked(t, s, workspaceID, tokenOf(owner), 1)
		assertTimesAsked(t, s, workspaceID, tokenOf(viewer), 1)
		release()

		for i, want := range []meeting.MemberAccess{ownersAccess(), viewersAccess()} {
			got := <-answers[i]
			if got.err != nil {
				t.Fatalf("OfMember: %v", got.err)
			}
			assertAccess(t, got.access, want)
		}
	})
}

func TestACallGoesOnForTheOthersWhenTheRequestThatStartedItIsGone(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		s := newStand()
		workspaceID := newWorkspaceID()
		s.monolith.memberHas(workspaceID, owner, ownersAccess())
		release := s.monolith.holdsCalls()

		gone, leave := context.WithCancel(t.Context())
		first := s.askAtOnce(gone, workspaceID, tokenOf(owner))[0]
		synctest.Wait()
		second := s.askAtOnce(t.Context(), workspaceID, tokenOf(owner))[0]
		synctest.Wait()
		leave()
		synctest.Wait()
		release()

		for _, answer := range []chan result{first, second} {
			got := <-answer
			if got.err != nil {
				t.Fatalf("OfMember: %v", got.err)
			}
			assertAccess(t, got.access, ownersAccess())
		}
		assertTimesAsked(t, s, workspaceID, tokenOf(owner), 1)
	})
}

func TestTheSweepRemovesTheExpiredAnswersAndKeepsTheLiveOnes(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		s := newStand()
		workspaceID := newWorkspaceID()
		s.monolith.memberHas(workspaceID, owner, ownersAccess())
		s.mustGetAccess(t, workspaceID, tokenOf(owner))
		s.mustGetAccess(t, workspaceID, tokenOf(viewer))
		ticks := make(chan time.Time)
		stop := s.cache.StartSweeping(ticks)

		s.clock.passes(time.Minute)
		ticks <- s.clock.Now()
		stop()

		s.cache.mu.Lock()
		defer s.cache.mu.Unlock()
		if _, isKept := s.cache.answers[tokenIn{workspaceID: workspaceID, token: tokenOf(viewer).Raw}]; isKept {
			t.Error("the refusal, expired, is still kept")
		}
		if _, isKept := s.cache.answers[tokenIn{workspaceID: workspaceID, token: tokenOf(owner).Raw}]; !isKept {
			t.Error("the owner's access, live, was swept")
		}
	})
}

func TestStoppingTheSweepEndsItAndWaitsForIt(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		s := newStand()
		ticks := make(chan time.Time, 1)
		stop := s.cache.StartSweeping(ticks)

		stop()
		ticks <- s.clock.Now()
		synctest.Wait()

		if len(ticks) != 1 {
			t.Error("the sweep took a tick after it was stopped")
		}
	})
}
