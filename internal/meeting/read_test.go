package meeting_test

import (
	"errors"
	"reflect"
	"testing"
	"uuid"

	"github.com/nikitasomik/go-meet-service/internal/meeting"
)

func keptMeeting() meeting.Meeting {
	return meeting.Meeting{
		ID: uuid.NewV7(), WorkspaceID: uuid.NewV7(), CreatorID: host,
		Status: meeting.StatusOpen, CreatedAt: tenOClock(),
	}
}

func TestReadGivesTheMeetingToAMemberWhoMayView(t *testing.T) {
	t.Parallel()
	kept := keptMeeting()
	access := &fakeAccess{ofMembers: map[member]meeting.MemberAccess{
		{kept.WorkspaceID, viewer}: {Permissions: []meeting.Permission{meeting.PermissionView}},
	}}
	meetings := &fakeMeetings{kept: map[uuid.UUID]meeting.Meeting{kept.ID: kept}}

	got, err := meeting.NewReader(access, meetings).Read(t.Context(), tokenOf(viewer), kept.ID)
	if err != nil {
		t.Fatalf("Read: %v", err)
	}

	if !reflect.DeepEqual(got, kept) {
		t.Errorf("got %+v, want %+v", got, kept)
	}
}

func TestReadSaysNotFoundOutsideTheUsersReach(t *testing.T) {
	t.Parallel()
	kept := keptMeeting()
	// A permission that is not view: membership alone does not open a meeting.
	withoutView := meeting.MemberAccess{Permissions: []meeting.Permission{meeting.PermissionHostMeetings}}

	cases := map[string]struct {
		userID    meeting.UserID
		id        uuid.UUID
		wantAsked int
	}{
		"someone who is not a member":            {userID: stranger, id: kept.ID, wantAsked: 1},
		"a member without view":                  {userID: host, id: kept.ID, wantAsked: 1},
		"a meeting that does not exist, unasked": {userID: viewer, id: uuid.NewV7(), wantAsked: 0},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			access := &fakeAccess{ofMembers: map[member]meeting.MemberAccess{
				{kept.WorkspaceID, viewer}: {Permissions: []meeting.Permission{meeting.PermissionView}},
				{kept.WorkspaceID, host}:   withoutView,
			}}
			meetings := &fakeMeetings{kept: map[uuid.UUID]meeting.Meeting{kept.ID: kept}}

			_, err := meeting.NewReader(access, meetings).Read(t.Context(), tokenOf(c.userID), c.id)

			if !errors.Is(err, meeting.ErrNotFound) {
				t.Errorf("got %v, want meeting.ErrNotFound", err)
			}
			if access.asked != c.wantAsked {
				t.Errorf("the monolith was asked %d times, want %d", access.asked, c.wantAsked)
			}
		})
	}
}

func TestReadDoesNotKnowWhileTheMonolithDoesNotSay(t *testing.T) {
	t.Parallel()
	kept := keptMeeting()
	meetings := &fakeMeetings{kept: map[uuid.UUID]meeting.Meeting{kept.ID: kept}}

	_, err := meeting.NewReader(&fakeAccess{unknown: true}, meetings).Read(t.Context(), tokenOf(host), kept.ID)

	if !errors.Is(err, meeting.ErrAccessUnknown) {
		t.Errorf("got %v, want meeting.ErrAccessUnknown", err)
	}
}
