package meeting_test

import (
	"context"
	"log/slog"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nikitasomik/go-meet-service/internal/meeting"
)

// runRounds runs the rounds and returns what stops them and waits for them.
func runRounds(t *testing.T, rounds *meeting.Rounds, ticks <-chan time.Time) (stop func()) {
	t.Helper()

	ctx, cancel := context.WithCancel(t.Context())
	stopped := make(chan struct{})
	go func() {
		defer close(stopped)
		rounds.Run(ctx, ticks)
	}()
	return func() {
		cancel()
		<-stopped
	}
}

// comes waits for what the rounds are to do, and fails the test when they do not.
func comes(t *testing.T, done <-chan struct{}, what string) {
	t.Helper()

	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatalf("5 seconds without %s", what)
	}
}

func roundsOver(tracks *fakeTracks, recorder *fakeRecorder, kept ...meeting.Meeting) *meeting.Rounds {
	meetings := keeping(kept...)
	return meeting.NewRounds(
		newEnderAt(tenOClock, &fakeAccess{}, meetings, &fakeRooms{}),
		newTrackKeeperAt(tenOClock, meetings, tracks, recorder),
		slog.New(slog.DiscardHandler),
	)
}

func TestARoundAtTheStartAndAtEachTickRecordsTheWaitingTracks(t *testing.T) {
	t.Parallel()
	recorded := recordedMeeting()
	tracks := &fakeTracks{kept: []meeting.RecordedTrack{trackOf(recorded.ID, "TR_AMbefore", meeting.TrackWaiting)}}
	recorder := &fakeRecorder{down: true}
	ticks := make(chan time.Time)

	stop := runRounds(t, roundsOver(tracks, recorder, recorded), ticks)
	// The first tick is taken only once the start's round is over.
	ticks <- tenOClock()
	recorder.isDown(false)
	ticks <- tenOClock()
	ticks <- tenOClock()
	stop()

	if got := tracks.all(); got[0].Status != meeting.TrackRecording {
		t.Errorf("kept %+v, want it recording at a tick after LiveKit came back", got)
	}
}

func TestAWokenRoundRecordsAPublishedTrackWithoutWaitingForTheTick(t *testing.T) {
	t.Parallel()
	recorded := recordedMeeting()
	meetings, recorder := keeping(recorded), &fakeRecorder{}
	tracks := &fakeTracks{kept: []meeting.RecordedTrack{trackOf(recorded.ID, "TR_AMbefore", meeting.TrackWaiting)}}
	asked, goOn := make(chan struct{}, 2), make(chan struct{})
	recorder.whileStarting = func() {
		asked <- struct{}{}
		<-goOn
	}
	ender := newEnder(&fakeAccess{}, meetings, &fakeRooms{})
	keeper := newTrackKeeperAt(tenOClock, meetings, tracks, recorder)
	rounds := meeting.NewRounds(ender, keeper, slog.New(slog.DiscardHandler))
	neverTicks := make(chan time.Time)

	stop := runRounds(t, rounds, neverTicks)
	defer stop()
	letGoOn := sync.OnceFunc(func() { close(goOn) })
	defer letGoOn()
	// The round of the start has read its tracks: the one published now is not among them.
	comes(t, asked, "LiveKit asked to record the track from before the start")
	err := meeting.NewWebhookTaker(fakeWebhooks{}, ender, keeper, rounds).
		Take(t.Context(), fakeSignature, audioPublished(recorded.ID))
	if err != nil {
		t.Fatalf("Take: %v", err)
	}

	letGoOn()
	comes(t, asked, "LiveKit asked to record the published track, without a tick")
}

func TestTracksPublishedWhileARoundRunsAreEachRecordedOnceByTheRoundAfterIt(t *testing.T) {
	t.Parallel()
	recorded := recordedMeeting()
	tracks := &fakeTracks{kept: []meeting.RecordedTrack{trackOf(recorded.ID, "TR_AMfirst", meeting.TrackWaiting)}}
	recorder := &fakeRecorder{}
	started, goOn := make(chan struct{}, 10), make(chan struct{})
	var atOnce, mostAtOnce atomic.Int32
	recorder.whileStarting = func() {
		mostAtOnce.Store(max(mostAtOnce.Load(), atOnce.Add(1)))
		defer atOnce.Add(-1)
		started <- struct{}{}
		<-goOn
	}
	rounds := roundsOver(tracks, recorder, recorded)
	ticks := make(chan time.Time)

	stop := runRounds(t, rounds, ticks)
	comes(t, started, "LiveKit asked for the first track")
	if err := tracks.AddOnce(t.Context(), trackOf(recorded.ID, "TR_AMsecond", meeting.TrackWaiting)); err != nil {
		t.Fatalf("AddOnce: %v", err)
	}
	rounds.Wake()
	rounds.Wake()
	close(goOn)
	comes(t, started, "LiveKit asked for the second track")
	// Taken only once every round asked for above is over.
	ticks <- tenOClock()
	ticks <- tenOClock()
	stop()

	want := []meeting.TrackID{"TR_AMfirst", "TR_AMsecond"}
	if asked := recorder.tracksAskedFor(); !slices.Equal(asked, want) {
		t.Errorf("LiveKit was asked to record %v, want each track once", asked)
	}
	if most := mostAtOnce.Load(); most != 1 {
		t.Errorf("%d rounds asked LiveKit at once, want one", most)
	}
}

func TestARoundAsksForTheTracksPublishedTogetherAtOnce(t *testing.T) {
	t.Parallel()
	recorded := recordedMeeting()
	tracks := &fakeTracks{kept: []meeting.RecordedTrack{
		trackOf(recorded.ID, "TR_AMfirst", meeting.TrackWaiting),
		trackOf(recorded.ID, "TR_AMsecond", meeting.TrackWaiting),
	}}
	recorder := &fakeRecorder{}
	started := make(chan struct{}, 2)
	bothStarted := make(chan struct{})
	recorder.whileStarting = func() {
		started <- struct{}{}
		<-bothStarted
	}

	stop := runRounds(t, roundsOver(tracks, recorder, recorded), make(chan time.Time))
	for range 2 {
		comes(t, started, "LiveKit asked for the second track before it answered about the first")
	}
	close(bothStarted)
	stop()

	want := []meeting.TrackID{"TR_AMfirst", "TR_AMsecond"}
	if asked := recorder.tracksAskedFor(); !slices.Equal(asked, want) {
		t.Errorf("LiveKit was asked to record %v, want each track once", asked)
	}
}
