package meeting_test

import (
	"errors"
	"fmt"
	"reflect"
	"testing"
	"uuid"

	"github.com/nikitasomik/go-meet-service/internal/meeting"
)

func viewOf(kept meeting.Meeting, userID meeting.UserID) *fakeAccess {
	return &fakeAccess{ofMembers: map[member]meeting.MemberAccess{
		{kept.WorkspaceID, userID}: {Permissions: []meeting.Permission{meeting.PermissionView}},
	}}
}

func TestJoinOpensTheRoomOnTheFirstJoinAndLetsTheMemberIn(t *testing.T) {
	t.Parallel()

	for name, limits := range map[string]*meeting.Limits{
		"a meeting with limits":    {Participants: 10, Minutes: 120},
		"a meeting without limits": nil,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			kept := keptMeeting()
			kept.Limits = limits
			meetings := &fakeMeetings{kept: map[uuid.UUID]meeting.Meeting{kept.ID: kept}}
			rooms := &fakeRooms{}

			entry, err := meeting.NewJoiner(viewOf(kept, viewer), meetings, rooms).Join(t.Context(), viewer, kept.ID)
			if err != nil {
				t.Fatalf("Join: %v", err)
			}

			want := meeting.RoomEntry{
				MeetingID: kept.ID,
				URL:       "wss://livekit.example.com",
				Token:     fmt.Sprintf("the LiveKit token of user %d for the room %s", viewer, kept.ID),
			}
			if entry != want {
				t.Errorf("got %+v, want %+v", entry, want)
			}
			if !reflect.DeepEqual(rooms.opened, []meeting.Meeting{kept}) {
				t.Errorf("opened rooms for %+v, want one for the meeting as it was kept, with its limits", rooms.opened)
			}
			if !meetings.kept[kept.ID].HasRoom {
				t.Error("the meeting is kept without a room, want it to have one")
			}
		})
	}
}

func TestJoinOpensNoSecondRoomForAMeetingThatHasOne(t *testing.T) {
	t.Parallel()
	kept := keptMeeting()
	kept.HasRoom = true
	meetings := &fakeMeetings{kept: map[uuid.UUID]meeting.Meeting{kept.ID: kept}}
	// LiveKit is not asked, so its being down does not matter.
	rooms := &fakeRooms{down: true}

	entry, err := meeting.NewJoiner(viewOf(kept, viewer), meetings, rooms).Join(t.Context(), viewer, kept.ID)
	if err != nil {
		t.Fatalf("Join: %v", err)
	}

	if entry.MeetingID != kept.ID || entry.Token == "" {
		t.Errorf("got %+v, want an entry to the room of %s", entry, kept.ID)
	}
	if len(rooms.opened) != 0 || meetings.updated != 0 {
		t.Errorf("opened %d rooms and updated the meeting %d times, want neither", len(rooms.opened), meetings.updated)
	}
}

func TestJoinRefusesAndOpensNoRoom(t *testing.T) {
	t.Parallel()
	open := keptMeeting()
	ended := keptMeeting()
	ended.Status = meeting.StatusEnded
	endedWithARoom := ended
	endedWithARoom.ID, endedWithARoom.HasRoom = uuid.NewV7(), true

	cases := map[string]struct {
		userID  meeting.UserID
		id      uuid.UUID
		unknown bool
		want    error
	}{
		"a member, when the meeting has ended":                {userID: viewer, id: ended.ID, want: meeting.ErrEnded},
		"a member, when a meeting that had a room has ended":  {userID: viewer, id: endedWithARoom.ID, want: meeting.ErrEnded},
		"someone who is not a member":                         {userID: stranger, id: open.ID, want: meeting.ErrNotFound},
		"someone who is not a member, when it has ended":      {userID: stranger, id: ended.ID, want: meeting.ErrNotFound},
		"a member without view":                               {userID: host, id: open.ID, want: meeting.ErrNotFound},
		"anyone, when no meeting has the id":                  {userID: viewer, id: uuid.NewV7(), want: meeting.ErrNotFound},
		"a member, while the monolith does not say":           {userID: viewer, id: open.ID, unknown: true, want: meeting.ErrAccessUnknown},
		"a member of an ended one, while the monolith is out": {userID: viewer, id: ended.ID, unknown: true, want: meeting.ErrAccessUnknown},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			view := []meeting.Permission{meeting.PermissionView}
			access := &fakeAccess{unknown: c.unknown, ofMembers: map[member]meeting.MemberAccess{
				{open.WorkspaceID, viewer}:           {Permissions: view},
				{ended.WorkspaceID, viewer}:          {Permissions: view},
				{endedWithARoom.WorkspaceID, viewer}: {Permissions: view},
				{open.WorkspaceID, host}:             {Permissions: []meeting.Permission{meeting.PermissionHostMeetings}},
			}}
			meetings := &fakeMeetings{kept: map[uuid.UUID]meeting.Meeting{
				open.ID: open, ended.ID: ended, endedWithARoom.ID: endedWithARoom,
			}}
			rooms := &fakeRooms{}

			entry, err := meeting.NewJoiner(access, meetings, rooms).Join(t.Context(), c.userID, c.id)

			if !errors.Is(err, c.want) {
				t.Errorf("got %v, want %v", err, c.want)
			}
			if entry != (meeting.RoomEntry{}) {
				t.Errorf("got the entry %+v, want none", entry)
			}
			if len(rooms.opened) != 0 || meetings.updated != 0 {
				t.Errorf("opened %d rooms and updated the meeting %d times, want neither", len(rooms.opened), meetings.updated)
			}
		})
	}
}

func TestJoinLetsNobodyInWhileLiveKitDoesNotOpenTheRoom(t *testing.T) {
	t.Parallel()
	kept := keptMeeting()
	meetings := &fakeMeetings{kept: map[uuid.UUID]meeting.Meeting{kept.ID: kept}}
	rooms := &fakeRooms{down: true}
	joiner := meeting.NewJoiner(viewOf(kept, viewer), meetings, rooms)

	entry, err := joiner.Join(t.Context(), viewer, kept.ID)

	if !errors.Is(err, meeting.ErrRoomNotOpened) || entry != (meeting.RoomEntry{}) {
		t.Errorf("got %+v, %v, want no entry and meeting.ErrRoomNotOpened", entry, err)
	}
	if meetings.kept[kept.ID].HasRoom {
		t.Error("the meeting is kept with a room that was not opened")
	}

	rooms.down = false
	if _, err := joiner.Join(t.Context(), viewer, kept.ID); err != nil {
		t.Fatalf("Join once LiveKit is back: %v", err)
	}
	if len(rooms.opened) != 1 {
		t.Errorf("opened %d rooms once LiveKit was back, want 1", len(rooms.opened))
	}
}

func TestJoinFailsWhenTheMeetingCannotBeLoaded(t *testing.T) {
	t.Parallel()

	_, err := meeting.NewJoiner(&fakeAccess{}, &fakeMeetings{failed: true}, &fakeRooms{}).Join(t.Context(), viewer, uuid.NewV7())

	if !errors.Is(err, errStorageFailed) {
		t.Errorf("got %v, want the storage's failure", err)
	}
}
