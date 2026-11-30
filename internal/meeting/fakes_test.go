package meeting_test

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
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

// fakeWebhooks reads a webhook written as "<signature>" and "room_finished <room>": signed
// when the signature is its own, about a finished room when the body says so, and not to
// be read when the body is empty.
type fakeWebhooks struct{}

const fakeSignature = "signed by the fake LiveKit"

func (fakeWebhooks) FinishedRoomIn(signature string, body []byte) (uuid.UUID, bool, error) {
	if signature != fakeSignature {
		return uuid.UUID{}, false, meeting.ErrWebhookNotSigned
	}
	if len(body) == 0 {
		return uuid.UUID{}, false, meeting.ErrWebhookNotRead
	}
	event, room, _ := strings.Cut(string(body), " ")
	if event != "room_finished" {
		return uuid.UUID{}, false, nil
	}
	if meetingID, err := uuid.Parse(room); err == nil {
		return meetingID, true, nil
	}
	return uuid.UUID{}, false, nil
}
