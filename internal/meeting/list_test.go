package meeting_test

import (
	"errors"
	"reflect"
	"testing"
	"uuid"

	"github.com/nikitasomik/go-meet-service/internal/meeting"
)

func firstPage() meeting.Page {
	return meeting.Page{Number: 1, Size: 20}
}

func TestListGivesTheMeetingsOfTheWorkspaceToWhoeverMayViewIt(t *testing.T) {
	t.Parallel()
	open := meeting.Meeting{ID: uuid.NewV7(), WorkspaceID: uuid.NewV7(), CreatorID: host, Status: meeting.StatusOpen, CreatedAt: tenOClock()}
	elsewhere := meeting.Meeting{ID: uuid.NewV7(), WorkspaceID: uuid.NewV7(), CreatorID: host, Status: meeting.StatusOpen, CreatedAt: tenOClock()}
	access := &fakeAccess{ofMembers: map[member]meeting.MemberAccess{
		{open.WorkspaceID, viewer}: {Permissions: []meeting.Permission{meeting.PermissionView}},
	}}

	got, err := meeting.NewReader(access, keeping(open, elsewhere)).
		List(t.Context(), tokenOf(viewer), open.WorkspaceID, meeting.StatusOpen, firstPage())
	if err != nil {
		t.Fatalf("List: %v", err)
	}

	if want := (meeting.PageOfMeetings{Meetings: []meeting.Meeting{open}, Total: 1}); !reflect.DeepEqual(got, want) {
		t.Errorf("got %+v, want %+v", got, want)
	}
}

func TestListRefuses(t *testing.T) {
	t.Parallel()

	workspaceID := uuid.NewV7()
	cases := map[string]struct {
		userID        meeting.UserID
		unknown       bool
		storageFailed bool
		want          error
	}{
		"someone who is not a member":      {userID: stranger, want: meeting.ErrNotFound},
		"a member without view":            {userID: host, want: meeting.ErrNotFound},
		"anyone while the monolith is out": {userID: viewer, unknown: true, want: meeting.ErrAccessUnknown},
		"a member when the storage fails":  {userID: viewer, storageFailed: true, want: errStorageFailed},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			access := &fakeAccess{unknown: c.unknown, ofMembers: map[member]meeting.MemberAccess{
				{workspaceID, viewer}: {Permissions: []meeting.Permission{meeting.PermissionView}},
				{workspaceID, host}:   {Permissions: []meeting.Permission{meeting.PermissionHostMeetings}},
			}}

			_, err := meeting.NewReader(access, &fakeMeetings{failed: c.storageFailed}).
				List(t.Context(), tokenOf(c.userID), workspaceID, meeting.AnyStatus, firstPage())

			if !errors.Is(err, c.want) {
				t.Errorf("got %v, want %v", err, c.want)
			}
		})
	}
}
