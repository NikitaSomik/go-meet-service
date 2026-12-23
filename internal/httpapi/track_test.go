package httpapi_test

import (
	"context"
	"net/http"
	"slices"
	"sync"
	"testing"
	"time"
	"uuid"

	"github.com/jackc/pgx/v5"

	"github.com/nikitasomik/go-meet-service/internal/meeting"
)

// trackPublishedWebhook is LiveKit's webhook about a published track, as it writes one: it
// leaves out the kind of an audio track, the first of the kinds.
func trackPublishedWebhook(room, trackID, kind string) []byte {
	return []byte(`{"event":"track_published","room":{"sid":"RM_x7Kq2LmP9aBc","name":"` + room + `"},` +
		`"participant":{"sid":"PA_q8Lm3","identity":"7"},"track":{"sid":"` + trackID + `"` + kind + `,"mimeType":"audio/red"},` +
		`"id":"EV_p3Nf8QzT1uVw","createdAt":"4161060180"}`)
}

const (
	audioKindLeftOut = ""
	videoKind        = `,"type":"VIDEO"`
)

func (s *stand) meetingWithARoomAndRecording(t *testing.T, recorded string) string {
	t.Helper()

	workspaceID := newWorkspaceID()
	s.monolith.memberWithoutLimitsHas(workspaceID, owner, ownersPermissions())
	got := s.startMeeting(t, s.tokenOf(t, owner), `{"workspace_id": "`+workspaceID+`", "recorded": `+recorded+`}`)
	if got.status != http.StatusCreated {
		t.Fatalf("start: got %d %s", got.status, got.body)
	}
	id := meetingIDIn(t, got.body)
	if got := s.joinMeeting(t, s.tokenOf(t, owner), id); got.status != http.StatusOK {
		t.Fatalf("join: got %d %s", got.status, got.body)
	}
	return id
}

// tracksStored are the tracks in the stand's tables, each in one line, by their ids.
func (s *stand) tracksStored(t *testing.T) []string {
	t.Helper()

	rows, err := s.database.Query(t.Context(),
		`SELECT concat_ws(' ', id, meeting_id, user_id, status, file_key, to_char(file_began_at AT TIME ZONE 'UTC', 'HH24:MI:SS.MS'))
		FROM recorded_tracks ORDER BY id`)
	if err != nil {
		t.Fatalf("read the tracks: %v", err)
	}
	stored, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		t.Fatalf("read the tracks: %v", err)
	}
	return stored
}

func (s *stand) assertTracksStored(t *testing.T, when string, want ...string) {
	t.Helper()

	if got := s.tracksStored(t); !slices.Equal(got, want) {
		t.Errorf("%s the tracks are %q, want %q", when, got, want)
	}
}

func TestAnAudioTrackOfARecordedMeetingIsRecordedAndKeptWithItsFileAndWhenItBegan(t *testing.T) {
	t.Parallel()
	s := newStandWithTablesOfItsOwn(t)
	id := s.meetingWithARoomAndRecording(t, "true")
	for _, body := range [][]byte{
		trackPublishedWebhook(id, "TR_AMfirst", audioKindLeftOut),
		trackPublishedWebhook(id, "TR_AMsecond", audioKindLeftOut),
		trackPublishedWebhook(id, "TR_AMfirst", audioKindLeftOut),
	} {
		assertWebhookTaken(t, s.tellOfLiveKit(t, signedByLiveKit(t, body), body))
	}
	s.assertTracksStored(t, "after the webhooks, one of which came twice,",
		"TR_AMfirst "+id+" 7 waiting", "TR_AMsecond "+id+" 7 waiting")

	s.followTracks(t)
	s.assertTracksStored(t, "after a round", "TR_AMfirst "+id+" 7 recording", "TR_AMsecond "+id+" 7 recording")

	s.liveKit.finishesRecording(uuid.MustParse(id), tenOClock().Add(3*time.Minute+120*time.Millisecond))
	s.followTracks(t)
	s.assertTracksStored(t, "after the recordings ended",
		"TR_AMfirst "+id+" 7 finished recordings/"+id+"/TR_AMfirst.ogg 10:03:00.120",
		"TR_AMsecond "+id+" 7 finished recordings/"+id+"/TR_AMsecond.ogg 10:03:00.120")
}

func (s *stand) followTracks(t *testing.T) {
	t.Helper()

	if err := s.tracks.FollowUnsettled(t.Context()); err != nil {
		t.Fatalf("FollowUnsettled: %v", err)
	}
}

func TestAPublishedTrackWakesTheRoundThatHasItRecorded(t *testing.T) {
	t.Parallel()
	s := newStandWithTablesOfItsOwn(t)
	id := s.meetingWithARoomAndRecording(t, "true")
	before := meeting.AudioTrackPublished{MeetingID: uuid.MustParse(id), TrackID: "TR_AMbefore", UserID: owner}
	if _, err := s.tracks.KeepPublished(t.Context(), before); err != nil {
		t.Fatalf("KeepPublished: %v", err)
	}
	asked, goOn := make(chan struct{}, 2), make(chan struct{})
	s.liveKit.whileStarting = func() {
		asked <- struct{}{}
		<-goOn
	}
	ctx, stop := context.WithCancel(t.Context())
	stopped := make(chan struct{})
	neverTicks := make(chan time.Time)
	go func() {
		defer close(stopped)
		s.rounds.Run(ctx, neverTicks)
	}()
	defer func() {
		stop()
		<-stopped
	}()
	letGoOn := sync.OnceFunc(func() { close(goOn) })
	defer letGoOn()
	// The round of the start has read its tracks: the one published now is not among them.
	select {
	case <-asked:
	case <-time.After(5 * time.Second):
		t.Fatal("5 seconds without LiveKit asked to record the track from before the start")
	}
	body := trackPublishedWebhook(id, "TR_AMk7Qz", audioKindLeftOut)

	assertWebhookTaken(t, s.tellOfLiveKit(t, signedByLiveKit(t, body), body))
	letGoOn()

	want := []string{"TR_AMbefore " + id + " 7 recording", "TR_AMk7Qz " + id + " 7 recording"}
	for deadline := time.Now().Add(5 * time.Second); !slices.Equal(s.tracksStored(t), want); {
		if time.Now().After(deadline) {
			t.Fatalf("5 seconds after the webhook the tracks are %q, want %q", s.tracksStored(t), want)
		}
	}
}

func TestATrackLeftWaitingWhenItsMeetingEndsIsFailed(t *testing.T) {
	t.Parallel()
	s := newStandWithTablesOfItsOwn(t)
	id := s.meetingWithARoomAndRecording(t, "true")
	body := trackPublishedWebhook(id, "TR_AMk7Qz", audioKindLeftOut)
	assertWebhookTaken(t, s.tellOfLiveKit(t, signedByLiveKit(t, body), body))
	s.liveKit.isDown(true)
	s.followTracks(t)
	s.assertTracksStored(t, "while LiveKit is down", "TR_AMk7Qz "+id+" 7 waiting")
	s.liveKit.isDown(false)
	assertNoContent(t, s.endMeeting(t, s.tokenOf(t, owner), id))

	s.followTracks(t)

	s.assertTracksStored(t, "after the meeting ended", "TR_AMk7Qz "+id+" 7 failed")
}

func TestATrackBeingRecordedIsFailedWhenLiveKitGivesItNoFile(t *testing.T) {
	t.Parallel()
	running := meeting.RoomRecording{TrackID: "TR_AMk7Qz", Status: meeting.RoomRecordingRunning}

	for name, c := range map[string]struct {
		says       []meeting.RoomRecording
		afterwards time.Duration
		want       string
	}{
		"its recording failed": {
			says: []meeting.RoomRecording{{TrackID: "TR_AMk7Qz", Status: meeting.RoomRecordingFailed, Failure: "upload failed"}}, want: "failed",
		},
		"its recording is unknown to LiveKit":               {want: "failed"},
		"it is recorded a second short of ten minutes more": {says: []meeting.RoomRecording{running}, afterwards: 10*time.Minute - time.Second, want: "recording"},
		"it is still recorded ten minutes after the end":    {says: []meeting.RoomRecording{running}, afterwards: 10 * time.Minute, want: "failed"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s := newStandWithTablesOfItsOwn(t)
			id := s.meetingWithARoomAndRecording(t, "true")
			body := trackPublishedWebhook(id, "TR_AMk7Qz", audioKindLeftOut)
			assertWebhookTaken(t, s.tellOfLiveKit(t, signedByLiveKit(t, body), body))
			s.followTracks(t)
			assertNoContent(t, s.endMeeting(t, s.tokenOf(t, owner), id))
			s.liveKit.saysOfTheRoom(uuid.MustParse(id), c.says...)
			s.clock.passes(c.afterwards)

			s.followTracks(t)

			s.assertTracksStored(t, "after the meeting ended", "TR_AMk7Qz "+id+" 7 "+c.want)
		})
	}
}

func TestATrackLiveKitRecordsWithoutSayingSoInTimeIsAskedForOnce(t *testing.T) {
	t.Parallel()
	s := newStandWithTablesOfItsOwn(t)
	s.liveKit.answersNoStart = true
	id := s.meetingWithARoomAndRecording(t, "true")
	body := trackPublishedWebhook(id, "TR_AMk7Qz", audioKindLeftOut)
	assertWebhookTaken(t, s.tellOfLiveKit(t, signedByLiveKit(t, body), body))

	s.followTracks(t)
	s.assertTracksStored(t, "after the answer that did not come", "TR_AMk7Qz "+id+" 7 waiting")
	s.clock.passes(10 * time.Second)
	s.followTracks(t)

	s.assertTracksStored(t, "after the next round", "TR_AMk7Qz "+id+" 7 recording")
	if asked := s.liveKit.timesAskedToRecord; asked != 1 {
		t.Errorf("LiveKit was asked to record the track %d times, want once", asked)
	}
}

func TestATrackWhoseWebhookComesAfterItsMeetingEndedIsStoredAndFailed(t *testing.T) {
	t.Parallel()
	s := newStandWithTablesOfItsOwn(t)
	id := s.meetingWithARoomAndRecording(t, "true")
	assertNoContent(t, s.endMeeting(t, s.tokenOf(t, owner), id))
	body := trackPublishedWebhook(id, "TR_AMk7Qz", audioKindLeftOut)

	assertWebhookTaken(t, s.tellOfLiveKit(t, signedByLiveKit(t, body), body))
	s.followTracks(t)

	s.assertTracksStored(t, "after a round", "TR_AMk7Qz "+id+" 7 failed")
}

func TestASignedWebhookThatIsNotAboutAnAudioTrackToRecordStoresNothingWith200(t *testing.T) {
	t.Parallel()
	s := newStandWithTablesOfItsOwn(t)
	recorded, notRecorded := s.meetingWithARoomAndRecording(t, "true"), s.meetingWithARoomAndRecording(t, "false")

	for name, body := range map[string][]byte{
		"a video track":                      trackPublishedWebhook(recorded, "TR_VCk7Qz", videoKind),
		"a track of a meeting not recorded":  trackPublishedWebhook(notRecorded, "TR_AMk7Qz", audioKindLeftOut),
		"a track in a room no meeting has":   trackPublishedWebhook(uuid.NewV7().String(), "TR_AMk7Qz", audioKindLeftOut),
		"a track in a room not named by one": trackPublishedWebhook("a-room-someone-else-made", "TR_AMk7Qz", audioKindLeftOut),
		"an egress that ended":               liveKitsWebhook("egress_ended", recorded),
	} {
		got := s.tellOfLiveKit(t, signedByLiveKit(t, body), body)

		if got.status != http.StatusOK || got.body != "" {
			t.Errorf("%s: got %d %q, want 200 and no body", name, got.status, got.body)
		}
		s.assertTracksStored(t, "after "+name)
	}
}

func TestAPublishedTrackLiveKitDidNotSignAnswers401AndStoresNothing(t *testing.T) {
	t.Parallel()
	s := newStandWithTablesOfItsOwn(t)
	body := trackPublishedWebhook(s.meetingWithARoomAndRecording(t, "true"), "TR_AMk7Qz", audioKindLeftOut)

	for name, signature := range map[string]string{
		"without a signature":        "",
		"signed with another secret": webhookSignature(t, body, "another-secret-of-32-bytes-for-tests"),
	} {
		got := s.tellOfLiveKit(t, signature, body)

		if got.status != http.StatusUnauthorized {
			t.Errorf("%s: got %d %s, want 401", name, got.status, got.body)
		}
		s.assertTracksStored(t, "after a webhook "+name)
	}
}

func TestAPublishedTrackThatCannotBeStoredIsRefusedSoThatLiveKitSendsItAgain(t *testing.T) {
	t.Parallel()
	s := newStandWithTablesOfItsOwn(t)
	body := trackPublishedWebhook(s.meetingWithARoomAndRecording(t, "true"), "TR_AMk7Qz", audioKindLeftOut)
	s.database.Close()

	got := s.tellOfLiveKit(t, signedByLiveKit(t, body), body)

	assertAnswer(t, got, http.StatusInternalServerError, errorDocument("500", "Server Error."))
}
