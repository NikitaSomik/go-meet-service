package meeting_test

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"
	"uuid"

	"github.com/nikitasomik/go-meet-service/internal/meeting"
)

// errStorageFailed stands for any failure of the place meetings are kept.
var errStorageFailed = errors.New("the storage failed")

// fakeAccess answers as the monolith would for the members it was given; anyone else is
// not a member. With unknown set, it does not say.
type fakeAccess struct {
	ofMembers map[member]meeting.MemberAccess
	unknown   bool
	asked     int
}

type member struct {
	workspaceID uuid.UUID
	userID      meeting.UserID
}

func (f *fakeAccess) OfMember(_ context.Context, workspaceID uuid.UUID, token meeting.AccessToken) (meeting.MemberAccess, error) {
	f.asked++
	if f.unknown {
		return meeting.MemberAccess{}, meeting.ErrAccessUnknown
	}
	return f.ofMembers[member{workspaceID, token.UserID}], nil
}

// tokenOf is an access token of the user, as Meet has verified it.
func tokenOf(userID meeting.UserID) meeting.AccessToken {
	return meeting.AccessToken{
		Raw:       fmt.Sprintf("eyJhbGciOiJSUzI1NiJ9.eyJzdWIiOiI%d.c2lnbmVk", userID),
		UserID:    userID,
		ExpiresAt: time.Date(2126, time.November, 14, 10, 15, 0, 0, time.UTC),
	}
}

type fakeMeetings struct {
	kept   map[uuid.UUID]meeting.Meeting
	failed bool
	// roomsKept counts the meetings that were kept as having a room.
	roomsKept int
	// changedMeanwhile, when set, is what another request did to a meeting after this one
	// read it.
	changedMeanwhile func(*meeting.Meeting)
	// heldTooLong is a meeting another request does not let go of.
	heldTooLong uuid.UUID
}

func (f *fakeMeetings) Add(_ context.Context, started meeting.Meeting) error {
	if f.failed {
		return errStorageFailed
	}
	if f.kept == nil {
		f.kept = map[uuid.UUID]meeting.Meeting{}
	}
	f.kept[started.ID] = started
	return nil
}

func (f *fakeMeetings) Find(_ context.Context, id uuid.UUID) (meeting.Meeting, error) {
	if f.failed {
		return meeting.Meeting{}, errStorageFailed
	}
	found, isKept := f.kept[id]
	if !isKept {
		return meeting.Meeting{}, meeting.ErrNotFound
	}
	return found, nil
}

// OfWorkspace gives every meeting kept of the workspace in the status: the order and the
// pages are the table's, tested there.
func (f *fakeMeetings) OfWorkspace(_ context.Context, workspaceID uuid.UUID, status meeting.Status, _ meeting.Page) (meeting.PageOfMeetings, error) {
	if f.failed {
		return meeting.PageOfMeetings{}, errStorageFailed
	}
	var listed meeting.PageOfMeetings
	for _, kept := range f.kept {
		if kept.WorkspaceID == workspaceID && (status == meeting.AnyStatus || kept.Status == status) {
			listed.Meetings = append(listed.Meetings, kept)
			listed.Total++
		}
	}
	return listed, nil
}

// HoldForRoom is the one of a single goroutine: nothing else holds the meeting meanwhile.
// What happened to the meeting between its read and its hold is set in changedMeanwhile.
func (f *fakeMeetings) HoldForRoom(ctx context.Context, id uuid.UUID, open func(ctx context.Context, held meeting.Meeting) error) (meeting.Meeting, error) {
	held, err := f.Find(ctx, id)
	if err != nil {
		return meeting.Meeting{}, err
	}
	if f.changedMeanwhile != nil {
		f.changedMeanwhile(&held)
		f.kept[id] = held
	}
	if err := open(ctx, held); err != nil {
		return meeting.Meeting{}, err
	}
	if !held.HasRoom {
		f.roomsKept++
	}
	held.HasRoom = true
	f.kept[id] = held
	return held, nil
}

// HoldToEnd is the one of a single goroutine, as HoldForRoom is.
func (f *fakeMeetings) HoldToEnd(
	ctx context.Context,
	id uuid.UUID,
	end func(ctx context.Context, held meeting.Meeting) (meeting.Meeting, error),
) (meeting.Meeting, error) {
	if id == f.heldTooLong {
		return meeting.Meeting{}, meeting.ErrHeldTooLong
	}
	held, err := f.Find(ctx, id)
	if err != nil {
		return meeting.Meeting{}, err
	}
	if f.changedMeanwhile != nil {
		f.changedMeanwhile(&held)
		f.kept[id] = held
	}
	ended, err := end(ctx, held)
	if err != nil {
		return meeting.Meeting{}, err
	}
	f.kept[id] = ended
	return ended, nil
}

// OutOfTime gives the meetings in the order they were started, so that a test knows which
// one is ended first.
func (f *fakeMeetings) OutOfTime(_ context.Context, at time.Time) ([]meeting.Meeting, error) {
	if f.failed {
		return nil, errStorageFailed
	}
	var outOfTime []meeting.Meeting
	for _, kept := range f.kept {
		if kept.Status != meeting.StatusOpen || kept.Limits == nil {
			continue
		}
		if !kept.CreatedAt.Add(time.Duration(kept.Limits.Minutes) * time.Minute).After(at) {
			outOfTime = append(outOfTime, kept)
		}
	}
	slices.SortFunc(outOfTime, func(a, b meeting.Meeting) int { return a.CreatedAt.Compare(b.CreatedAt) })
	return outOfTime, nil
}

// NotJoinedStartedBy gives them in the order they were started, as OutOfTime does.
func (f *fakeMeetings) NotJoinedStartedBy(_ context.Context, startedAt time.Time) ([]meeting.Meeting, error) {
	if f.failed {
		return nil, errStorageFailed
	}
	var notJoined []meeting.Meeting
	for _, kept := range f.kept {
		if kept.Status == meeting.StatusOpen && !kept.HasRoom && !kept.CreatedAt.After(startedAt) {
			notJoined = append(notJoined, kept)
		}
	}
	slices.SortFunc(notJoined, func(a, b meeting.Meeting) int { return a.CreatedAt.Compare(b.CreatedAt) })
	return notJoined, nil
}

// fakeRooms opens and closes rooms as LiveKit would and remembers for which meetings;
// while down, it does neither.
type fakeRooms struct {
	opened []meeting.Meeting
	closed []meeting.Meeting
	down   bool
	// closesNoRoomOf is a meeting whose room LiveKit does not close.
	closesNoRoomOf uuid.UUID
}

func (f *fakeRooms) Close(_ context.Context, of meeting.Meeting) error {
	if f.down || of.ID == f.closesNoRoomOf {
		return meeting.ErrRoomNotClosed
	}
	f.closed = append(f.closed, of)
	return nil
}

func (f *fakeRooms) Open(_ context.Context, of meeting.Meeting) error {
	if f.down {
		return meeting.ErrRoomNotOpened
	}
	f.opened = append(f.opened, of)
	return nil
}

func (f *fakeRooms) EntryFor(joined meeting.Meeting, userID meeting.UserID) (meeting.RoomEntry, error) {
	return meeting.RoomEntry{
		MeetingID: joined.ID,
		URL:       "wss://livekit.example.com",
		Token:     fmt.Sprintf("the LiveKit token of user %d for the room %s", userID, joined.ID),
	}, nil
}

// fakeWebhooks reads a webhook written as "<signature>" and either "room_finished <room>"
// or "audio_published <room> <track>", by the user 7: signed when the signature is its own, and not
// to be read when the body is empty.
type fakeWebhooks struct{}

const fakeSignature = "signed by the fake LiveKit"

func (fakeWebhooks) Read(signature string, body []byte) (meeting.RoomReport, error) {
	if signature != fakeSignature {
		return nil, meeting.ErrWebhookNotSigned
	}
	if len(body) == 0 {
		return nil, meeting.ErrWebhookNotRead
	}
	event, rest, _ := strings.Cut(string(body), " ")
	room, track, _ := strings.Cut(rest, " ")
	if meetingID, err := uuid.Parse(room); err == nil {
		switch event {
		case "room_finished":
			return meeting.RoomFinished{MeetingID: meetingID}, nil
		case "audio_published":
			return meeting.AudioTrackPublished{MeetingID: meetingID, TrackID: meeting.TrackID(track), UserID: 7}, nil
		}
	}
	return meeting.NothingToActOn{}, nil
}

func audioPublished(meetingID uuid.UUID) []byte {
	return []byte("audio_published " + meetingID.String() + " TR_AMk7Qz")
}

// fakeTracks keeps the tracks in the order they were added. It knows the end of a meeting
// from endedAt.
type fakeTracks struct {
	mu      sync.Mutex
	kept    []meeting.RecordedTrack
	endedAt map[uuid.UUID]time.Time
	failed  bool
	// keepsNothing fails only what became of a track, once it was added.
	keepsNothing bool
}

func (f *fakeTracks) AddOnce(_ context.Context, published meeting.RecordedTrack) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.failed {
		return errStorageFailed
	}
	if !slices.ContainsFunc(f.kept, func(kept meeting.RecordedTrack) bool { return kept.ID == published.ID }) {
		f.kept = append(f.kept, published)
	}
	return nil
}

func (f *fakeTracks) Unsettled(context.Context) ([]meeting.UnsettledTrack, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.failed {
		return nil, errStorageFailed
	}
	var unsettled []meeting.UnsettledTrack
	for _, kept := range f.kept {
		if kept.Status == meeting.TrackWaiting || kept.Status == meeting.TrackRecording {
			unsettled = append(unsettled, meeting.UnsettledTrack{RecordedTrack: kept, MeetingEndedAt: f.endedAt[kept.MeetingID]})
		}
	}
	return unsettled, nil
}

func (f *fakeTracks) Keep(_ context.Context, changed meeting.RecordedTrack) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.failed || f.keepsNothing {
		return errStorageFailed
	}
	for at := range f.kept {
		if f.kept[at].ID == changed.ID {
			f.kept[at] = changed
		}
	}
	return nil
}

func (f *fakeTracks) all() []meeting.RecordedTrack {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.kept)
}

// fakeRecorder records as LiveKit would and lists what it records, as LiveKit 1.14.0 and
// Egress 1.15.0 did when they were tried for ADR 0005. Down, it does neither.
type fakeRecorder struct {
	mu     sync.Mutex
	down   bool
	listed map[uuid.UUID][]meeting.RoomRecording
	// refuses are the tracks it does not start to record.
	refuses []meeting.TrackID
	// startsLate are the tracks it starts to record without answering in time, and
	// late the recordings of them that it does not list yet.
	startsLate []meeting.TrackID
	late       []meeting.RecordedTrack
	// whileStarting, when set, runs in the middle of starting a recording.
	whileStarting func()
	// afterListing, when set, runs once it has listed what it records.
	afterListing func()
	asked        []meeting.TrackID
}

func (f *fakeRecorder) Record(_ context.Context, track meeting.RecordedTrack) error {
	f.mu.Lock()
	whileStarting := f.whileStarting
	f.mu.Unlock()
	if whileStarting != nil {
		whileStarting()
	}

	f.mu.Lock()
	defer f.mu.Unlock()
	f.asked = append(f.asked, track.ID)
	if f.down || slices.Contains(f.refuses, track.ID) {
		return meeting.ErrTrackNotRecorded
	}
	if slices.Contains(f.startsLate, track.ID) {
		f.late = append(f.late, track)
		return meeting.ErrTrackNotRecorded
	}
	f.list(track)
	return nil
}

func (f *fakeRecorder) list(track meeting.RecordedTrack) {
	if f.listed == nil {
		f.listed = map[uuid.UUID][]meeting.RoomRecording{}
	}
	f.listed[track.MeetingID] = append(f.listed[track.MeetingID], meeting.RoomRecording{TrackID: track.ID, Status: meeting.RoomRecordingRunning})
}

// listsTheLate makes it list the recordings that started without an answer.
func (f *fakeRecorder) listsTheLate() {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, track := range f.late {
		f.list(track)
	}
	f.late = nil
}

func (f *fakeRecorder) RecordingsOf(_ context.Context, meetingID uuid.UUID) ([]meeting.RoomRecording, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.down {
		return nil, meeting.ErrRecordingsNotListed
	}
	if f.afterListing != nil {
		defer f.afterListing()
	}
	return slices.Clone(f.listed[meetingID]), nil
}

func (f *fakeRecorder) isDown(down bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.down = down
}

// tracksAskedFor are the tracks it was asked to record, by their ids.
func (f *fakeRecorder) tracksAskedFor() []meeting.TrackID {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Sorted(slices.Values(f.asked))
}

// fakeRecordings gives the recordings that are ready until they are kept as handed over.
type fakeRecordings struct {
	ready      []meeting.Recording
	handedOver map[uuid.UUID]time.Time
	failed     bool
	// failsOnce fails only the first load.
	failsOnce bool
	// keepsNothing fails only what was handed over.
	keepsNothing bool
}

func (f *fakeRecordings) ReadyToHandOver(context.Context) ([]meeting.Recording, error) {
	if f.failed {
		return nil, errStorageFailed
	}
	if f.failsOnce {
		f.failsOnce = false
		return nil, errStorageFailed
	}
	var ready []meeting.Recording
	for _, recording := range f.ready {
		if _, isHandedOver := f.handedOver[recording.MeetingID]; !isHandedOver {
			ready = append(ready, recording)
		}
	}
	return ready, nil
}

func (f *fakeRecordings) KeepHandedOver(_ context.Context, meetingID uuid.UUID, at time.Time) error {
	if f.keepsNothing {
		return errStorageFailed
	}
	if f.handedOver == nil {
		f.handedOver = map[uuid.UUID]time.Time{}
	}
	f.handedOver[meetingID] = at
	return nil
}

// fakeTranscriber takes recordings as Transcript does and remembers them.
type fakeTranscriber struct {
	taken []meeting.Recording
	asked int
	down  bool
	// silentOn is a meeting whose recording it never answers about.
	silentOn uuid.UUID
	// refuses is a meeting whose recording it does not take; refusesAll is every one.
	refuses    uuid.UUID
	refusesAll bool
}

func (f *fakeTranscriber) Take(_ context.Context, recording meeting.Recording) error {
	f.asked++
	if f.down || recording.MeetingID == f.silentOn {
		return meeting.ErrTranscriberUnavailable
	}
	if f.refusesAll || recording.MeetingID == f.refuses {
		return meeting.ErrRecordingRefused
	}
	f.taken = append(f.taken, recording)
	return nil
}
