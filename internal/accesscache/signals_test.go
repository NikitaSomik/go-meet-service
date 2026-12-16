package accesscache

import (
	"sync"
	"testing"
	"testing/synctest"
	"time"
	"uuid"

	"github.com/nikitasomik/go-meet-service/internal/meeting"
)

// ownersTokenForAnHour is a token that outlives every answer, so that what ends an answer
// in a test is the cache's own minutes and not the token's expiry.
func ownersTokenForAnHour() meeting.AccessToken {
	return tokenExpiringAt(owner, tenOClock().Add(time.Hour))
}

func TestWithSignalsTheAccessOfAMemberIsKeptFifteenMinutes(t *testing.T) {
	t.Parallel()

	cases := map[string]struct {
		later      time.Duration
		timesAsked int
	}{
		"five minutes later":              {later: 5 * time.Minute, timesAsked: 1},
		"just short of fifteen minutes":   {later: 15*time.Minute - time.Nanosecond, timesAsked: 1},
		"fifteen minutes later":           {later: 15 * time.Minute, timesAsked: 2},
		"more than fifteen minutes later": {later: 16 * time.Minute, timesAsked: 2},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s := newStand()
			s.cache.SignalsConnected()
			workspaceID := newWorkspaceID()
			s.monolith.memberHas(workspaceID, owner, ownersAccess())
			s.mustGetAccess(t, workspaceID, ownersTokenForAnHour())

			s.clock.passes(c.later)
			got := s.mustGetAccess(t, workspaceID, ownersTokenForAnHour())

			assertAccess(t, got, ownersAccess())
			assertTimesAsked(t, s, workspaceID, ownersTokenForAnHour(), c.timesAsked)
		})
	}
}

func TestWithSignalsARefusalIsStillKeptThirtySeconds(t *testing.T) {
	t.Parallel()
	s := newStand()
	s.cache.SignalsConnected()
	workspaceID := newWorkspaceID()
	s.mustGetAccess(t, workspaceID, ownersTokenForAnHour())

	s.clock.passes(30*time.Second - time.Nanosecond)
	s.mustGetAccess(t, workspaceID, ownersTokenForAnHour())
	assertTimesAsked(t, s, workspaceID, ownersTokenForAnHour(), 1)

	s.clock.passes(time.Nanosecond)
	s.mustGetAccess(t, workspaceID, ownersTokenForAnHour())
	assertTimesAsked(t, s, workspaceID, ownersTokenForAnHour(), 2)
}

func TestWithSignalsAnAnswerIsStillNotKeptPastItsTokensExpiry(t *testing.T) {
	t.Parallel()
	s := newStand()
	s.cache.SignalsConnected()
	workspaceID := newWorkspaceID()
	s.monolith.memberHas(workspaceID, owner, ownersAccess())
	token := tokenExpiringAt(owner, tenOClock().Add(10*time.Minute))
	s.mustGetAccess(t, workspaceID, token)

	s.clock.passes(10*time.Minute - time.Nanosecond)
	s.mustGetAccess(t, workspaceID, token)
	assertTimesAsked(t, s, workspaceID, token, 1)

	s.clock.passes(time.Nanosecond)
	s.mustGetAccess(t, workspaceID, token)
	assertTimesAsked(t, s, workspaceID, token, 2)
}

// keptAcrossTwoWorkspaces asks for a member on two devices and another member in one
// workspace, and for the member's first device in another, so that a test can see which of
// those answers a signal forgets.
type keptAcrossTwoWorkspaces struct {
	oneWorkspace, otherWorkspace uuid.UUID
	phone, laptop, viewers       meeting.AccessToken
}

func keepAnswersAcrossTwoWorkspaces(t *testing.T, s *stand) keptAcrossTwoWorkspaces {
	t.Helper()

	kept := keptAcrossTwoWorkspaces{
		oneWorkspace:   newWorkspaceID(),
		otherWorkspace: newWorkspaceID(),
		phone:          tokenOf(owner),
		laptop:         tokenOnASecondDeviceOf(owner),
		viewers:        tokenOf(viewer),
	}
	s.monolith.memberHas(kept.oneWorkspace, owner, ownersAccess())
	s.monolith.memberHas(kept.oneWorkspace, viewer, viewersAccess())
	s.monolith.memberHas(kept.otherWorkspace, owner, viewersAccess())
	kept.askForEach(t, s)
	return kept
}

func (k keptAcrossTwoWorkspaces) askForEach(t *testing.T, s *stand) {
	t.Helper()

	s.mustGetAccess(t, k.oneWorkspace, k.phone)
	s.mustGetAccess(t, k.oneWorkspace, k.laptop)
	s.mustGetAccess(t, k.oneWorkspace, k.viewers)
	s.mustGetAccess(t, k.otherWorkspace, k.phone)
}

func TestForgettingAMemberForgetsEveryTokenOfTheirsInThatWorkspaceAndNoOtherAnswer(t *testing.T) {
	t.Parallel()
	s := newStand()
	s.cache.SignalsConnected()
	kept := keepAnswersAcrossTwoWorkspaces(t, s)

	s.cache.ForgetMember(kept.oneWorkspace, owner)
	kept.askForEach(t, s)

	assertTimesAsked(t, s, kept.oneWorkspace, kept.phone, 2)
	assertTimesAsked(t, s, kept.oneWorkspace, kept.laptop, 2)
	assertTimesAsked(t, s, kept.oneWorkspace, kept.viewers, 1)
	assertTimesAsked(t, s, kept.otherWorkspace, kept.phone, 1)
}

func TestForgettingATokenForgetsItInEveryWorkspaceAndNoOtherAnswer(t *testing.T) {
	t.Parallel()
	s := newStand()
	s.cache.SignalsConnected()
	kept := keepAnswersAcrossTwoWorkspaces(t, s)

	s.cache.ForgetToken(kept.phone.ID)
	kept.askForEach(t, s)

	assertTimesAsked(t, s, kept.oneWorkspace, kept.phone, 2)
	assertTimesAsked(t, s, kept.otherWorkspace, kept.phone, 2)
	assertTimesAsked(t, s, kept.oneWorkspace, kept.laptop, 1)
	assertTimesAsked(t, s, kept.oneWorkspace, kept.viewers, 1)
}

func TestForgettingWhatIsNotKeptChangesNothing(t *testing.T) {
	t.Parallel()

	forgets := map[string]func(c *Cache, kept keptAcrossTwoWorkspaces){
		"a member of no workspace kept": func(c *Cache, _ keptAcrossTwoWorkspaces) {
			c.ForgetMember(newWorkspaceID(), owner)
		},
		"a user without an answer kept": func(c *Cache, kept keptAcrossTwoWorkspaces) {
			c.ForgetMember(kept.oneWorkspace, meeting.UserID(9))
		},
		"a token without an answer kept": func(c *Cache, _ keptAcrossTwoWorkspaces) {
			c.ForgetToken("a token logged out elsewhere")
		},
	}
	for name, forget := range forgets {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s := newStand()
			s.cache.SignalsConnected()
			kept := keepAnswersAcrossTwoWorkspaces(t, s)

			forget(s.cache, kept)
			kept.askForEach(t, s)

			assertTimesAsked(t, s, kept.oneWorkspace, kept.phone, 1)
			assertTimesAsked(t, s, kept.oneWorkspace, kept.laptop, 1)
			assertTimesAsked(t, s, kept.oneWorkspace, kept.viewers, 1)
			assertTimesAsked(t, s, kept.otherWorkspace, kept.phone, 1)
		})
	}
}

func TestTheSameSignalTwiceOrTwoOutOfOrderLeaveTheCacheAsOneForgetDoes(t *testing.T) {
	t.Parallel()

	signals := map[string]func(c *Cache, kept keptAcrossTwoWorkspaces){
		"the member forgotten twice": func(c *Cache, kept keptAcrossTwoWorkspaces) {
			c.ForgetMember(kept.oneWorkspace, owner)
			c.ForgetMember(kept.oneWorkspace, owner)
		},
		"the token, then the member": func(c *Cache, kept keptAcrossTwoWorkspaces) {
			c.ForgetToken(kept.phone.ID)
			c.ForgetMember(kept.oneWorkspace, owner)
		},
		"the member, then the token": func(c *Cache, kept keptAcrossTwoWorkspaces) {
			c.ForgetMember(kept.oneWorkspace, owner)
			c.ForgetToken(kept.phone.ID)
		},
	}
	for name, signal := range signals {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s := newStand()
			s.cache.SignalsConnected()
			kept := keepAnswersAcrossTwoWorkspaces(t, s)

			signal(s.cache, kept)
			kept.askForEach(t, s)
			kept.askForEach(t, s)

			assertTimesAsked(t, s, kept.oneWorkspace, kept.phone, 2)
			assertTimesAsked(t, s, kept.oneWorkspace, kept.laptop, 2)
			assertTimesAsked(t, s, kept.oneWorkspace, kept.viewers, 1)
		})
	}
}

func TestAnAnswerAskedBeforeASignalAndReturnedAfterItIsHandedOverAndNotKept(t *testing.T) {
	t.Parallel()

	signals := map[string]func(c *Cache, token meeting.AccessToken, workspaceID uuid.UUID){
		"the member forgotten": func(c *Cache, token meeting.AccessToken, workspaceID uuid.UUID) {
			c.ForgetMember(workspaceID, token.UserID)
		},
		"the token forgotten": func(c *Cache, token meeting.AccessToken, _ uuid.UUID) {
			c.ForgetToken(token.ID)
		},
		"the signals connected again": func(c *Cache, _ meeting.AccessToken, _ uuid.UUID) {
			c.SignalsConnected()
		},
	}
	for name, signal := range signals {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				s := newStand()
				s.cache.SignalsConnected()
				workspaceID := newWorkspaceID()
				s.monolith.memberHas(workspaceID, owner, ownersAccess())
				release := s.monolith.holdsCalls()

				answer := s.askAtOnce(t.Context(), workspaceID, tokenOf(owner))[0]
				synctest.Wait()
				signal(s.cache, tokenOf(owner), workspaceID)
				release()

				got := <-answer
				if got.err != nil {
					t.Fatalf("OfMember: %v", got.err)
				}
				assertAccess(t, got.access, ownersAccess())
				s.mustGetAccess(t, workspaceID, tokenOf(owner))
				assertTimesAsked(t, s, workspaceID, tokenOf(owner), 2)
			})
		})
	}
}

func TestARequestAfterASignalDoesNotWaitForTheCallAskedBeforeIt(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		s := newStand()
		s.cache.SignalsConnected()
		workspaceID := newWorkspaceID()
		s.monolith.memberHas(workspaceID, owner, ownersAccess())
		release := s.monolith.holdsCalls()

		before := s.askAtOnce(t.Context(), workspaceID, tokenOf(owner))[0]
		synctest.Wait()
		s.cache.ForgetMember(workspaceID, owner)
		after := s.askAtOnce(t.Context(), workspaceID, tokenOf(owner))[0]
		synctest.Wait()
		assertTimesAsked(t, s, workspaceID, tokenOf(owner), 2)
		release()

		for _, answer := range []chan result{before, after} {
			if got := <-answer; got.err != nil {
				t.Fatalf("OfMember: %v", got.err)
			}
		}
		s.mustGetAccess(t, workspaceID, tokenOf(owner))
		assertTimesAsked(t, s, workspaceID, tokenOf(owner), 2)
	})
}

func TestConnectingTheSignalsForgetsEveryAnswerKept(t *testing.T) {
	t.Parallel()
	s := newStand()
	kept := keepAnswersAcrossTwoWorkspaces(t, s)

	s.cache.SignalsConnected()
	kept.askForEach(t, s)

	assertTimesAsked(t, s, kept.oneWorkspace, kept.phone, 2)
	assertTimesAsked(t, s, kept.oneWorkspace, kept.laptop, 2)
	assertTimesAsked(t, s, kept.oneWorkspace, kept.viewers, 2)
	assertTimesAsked(t, s, kept.otherWorkspace, kept.phone, 2)
}

func TestLosingTheSignalsCutsAnAnswerToFiveMinutesFromTheLoss(t *testing.T) {
	t.Parallel()

	cases := map[string]struct {
		later      time.Duration
		timesAsked int
	}{
		"just short of five minutes after the loss": {later: 5*time.Minute - time.Nanosecond, timesAsked: 1},
		"five minutes after the loss":               {later: 5 * time.Minute, timesAsked: 2},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s := newStand()
			s.cache.SignalsConnected()
			workspaceID := newWorkspaceID()
			s.monolith.memberHas(workspaceID, owner, ownersAccess())
			s.mustGetAccess(t, workspaceID, ownersTokenForAnHour())
			s.clock.passes(2 * time.Minute)

			s.cache.SignalsLost()
			s.clock.passes(c.later)
			s.mustGetAccess(t, workspaceID, ownersTokenForAnHour())

			assertTimesAsked(t, s, workspaceID, ownersTokenForAnHour(), c.timesAsked)
		})
	}
}

func TestLosingTheSignalsLeavesAShorterAnswerAsItIs(t *testing.T) {
	t.Parallel()
	s := newStand()
	s.cache.SignalsConnected()
	workspaceID := newWorkspaceID()
	s.mustGetAccess(t, workspaceID, ownersTokenForAnHour())

	s.cache.SignalsLost()
	s.clock.passes(30 * time.Second)
	s.mustGetAccess(t, workspaceID, ownersTokenForAnHour())

	assertTimesAsked(t, s, workspaceID, ownersTokenForAnHour(), 2)
}

func TestWithoutSignalsAnAnswerIsKeptFiveMinutesAndFifteenOnceTheyAreBack(t *testing.T) {
	t.Parallel()
	s := newStand()
	s.cache.SignalsConnected()
	s.cache.SignalsLost()
	workspaceID := newWorkspaceID()
	s.monolith.memberHas(workspaceID, owner, ownersAccess())
	token := ownersTokenForAnHour()

	s.mustGetAccess(t, workspaceID, token)
	s.clock.passes(5 * time.Minute)
	s.mustGetAccess(t, workspaceID, token)
	assertTimesAsked(t, s, workspaceID, token, 2)

	s.cache.SignalsConnected()
	s.mustGetAccess(t, workspaceID, token)
	s.clock.passes(15*time.Minute - time.Nanosecond)
	s.mustGetAccess(t, workspaceID, token)
	assertTimesAsked(t, s, workspaceID, token, 3)
}

func TestSignalsAndRequestsAtOnceKeepTheCacheWhole(t *testing.T) {
	t.Parallel()
	s := newStand()
	workspaceID := newWorkspaceID()
	s.monolith.memberHas(workspaceID, owner, ownersAccess())
	tokens := []meeting.AccessToken{tokenOf(owner), tokenOnASecondDeviceOf(owner)}

	var wg sync.WaitGroup
	for i := range 50 {
		token := tokens[i%len(tokens)]
		wg.Go(func() { s.mustGetAccess(t, workspaceID, token) })
		switch i % 5 {
		case 0:
			wg.Go(func() { s.cache.ForgetMember(workspaceID, owner) })
		case 1:
			wg.Go(func() { s.cache.ForgetToken(token.ID) })
		case 2:
			wg.Go(s.cache.SignalsConnected)
		case 3:
			wg.Go(s.cache.SignalsLost)
		}
	}
	wg.Wait()

	assertAccess(t, s.mustGetAccess(t, workspaceID, tokenOf(owner)), ownersAccess())
}
