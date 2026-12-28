package meeting_test

import (
	"errors"
	"reflect"
	"testing"
	"time"
	"uuid"

	"github.com/nikitasomik/go-meet-service/internal/meeting"
)

const (
	host     = meeting.UserID(7)
	viewer   = meeting.UserID(8)
	stranger = meeting.UserID(9)
)

func tenOClock() time.Time {
	return time.Date(2026, time.November, 14, 10, 0, 0, 0, time.UTC)
}

func TestStartOpensAMeetingWithTheLimitsOfThatMoment(t *testing.T) {
	t.Parallel()

	for name, limits := range map[string]*meeting.Limits{
		"a plan with limits": {Participants: 10, Minutes: 120},
		"no limits":          nil,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			workspaceID := uuid.NewV7()
			access := &fakeAccess{ofMembers: map[member]meeting.MemberAccess{
				{workspaceID, host}: {Permissions: []meeting.Permission{meeting.PermissionView, meeting.PermissionHostMeetings}, Limits: limits},
			}}
			meetings := &fakeMeetings{}

			started, err := meeting.NewStarter(access, meetings, tenOClock).Start(t.Context(), tokenOf(host), workspaceID, "Weekly sync", notRecorded())
			if err != nil {
				t.Fatalf("Start: %v", err)
			}

			want := meeting.Meeting{
				ID: started.ID, WorkspaceID: workspaceID, CreatorID: host, Name: "Weekly sync",
				Status: meeting.StatusOpen, Limits: limits, CreatedAt: tenOClock(),
			}
			if !reflect.DeepEqual(started, want) {
				t.Errorf("got %+v, want %+v", started, want)
			}
			if started.ID[6]>>4 != 7 {
				t.Errorf("got id %s, want a UUIDv7", started.ID)
			}
			if kept := meetings.kept[started.ID]; !reflect.DeepEqual(kept, started) {
				t.Errorf("kept %+v, want the meeting that was returned", kept)
			}
		})
	}
}

func TestStartRefusesWhoMayNotHostAndKeepsNothing(t *testing.T) {
	t.Parallel()

	workspaceID := uuid.NewV7()
	cases := map[string]struct {
		userID  meeting.UserID
		unknown bool
		want    error
	}{
		"a member without host_meetings":   {userID: viewer, want: meeting.ErrMayNotHost},
		"someone who is not a member":      {userID: stranger, want: meeting.ErrNotFound},
		"anyone while the monolith is out": {userID: host, unknown: true, want: meeting.ErrAccessUnknown},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			access := &fakeAccess{unknown: c.unknown, ofMembers: map[member]meeting.MemberAccess{
				{workspaceID, host}:   {Permissions: []meeting.Permission{meeting.PermissionView, meeting.PermissionHostMeetings}},
				{workspaceID, viewer}: {Permissions: []meeting.Permission{meeting.PermissionView}},
			}}
			meetings := &fakeMeetings{}

			_, err := meeting.NewStarter(access, meetings, tenOClock).Start(t.Context(), tokenOf(c.userID), workspaceID, meeting.NoName, notRecorded())

			if !errors.Is(err, c.want) {
				t.Errorf("got %v, want %v", err, c.want)
			}
			if len(meetings.kept) != 0 {
				t.Errorf("kept %d meetings, want none", len(meetings.kept))
			}
		})
	}
}

func TestStartFailsWhenTheMeetingCannotBeKept(t *testing.T) {
	t.Parallel()
	workspaceID := uuid.NewV7()
	access := &fakeAccess{ofMembers: map[member]meeting.MemberAccess{
		{workspaceID, host}: {Permissions: []meeting.Permission{meeting.PermissionHostMeetings}},
	}}

	_, err := meeting.NewStarter(access, &fakeMeetings{failed: true}, tenOClock).Start(t.Context(), tokenOf(host), workspaceID, meeting.NoName, notRecorded())

	if !errors.Is(err, errStorageFailed) {
		t.Errorf("got %v, want the storage's failure", err)
	}
}

func notRecorded() meeting.RecordingChoice {
	return meeting.RecordingChoice{Recorded: false, Language: meeting.NoLanguage}
}

func TestStartKeepsTheRecordingChoiceOfTheCreator(t *testing.T) {
	t.Parallel()

	for name, choice := range map[string]meeting.RecordingChoice{
		"not recorded":                 notRecorded(),
		"recorded, language not given": {Recorded: true, Language: meeting.NoLanguage},
		"recorded in Ukrainian":        {Recorded: true, Language: meeting.LanguageUkrainian},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			workspaceID := uuid.NewV7()
			access := &fakeAccess{ofMembers: map[member]meeting.MemberAccess{
				{workspaceID, host}: {Permissions: []meeting.Permission{meeting.PermissionHostMeetings}},
			}}
			meetings := &fakeMeetings{}

			started, err := meeting.NewStarter(access, meetings, tenOClock).Start(t.Context(), tokenOf(host), workspaceID, meeting.NoName, choice)
			if err != nil {
				t.Fatalf("Start: %v", err)
			}

			if started.Recording != choice {
				t.Errorf("got %+v, want %+v", started.Recording, choice)
			}
			if kept := meetings.kept[started.ID].Recording; kept != choice {
				t.Errorf("kept %+v, want %+v", kept, choice)
			}
		})
	}
}

func TestStartRefusesALanguageWithoutARecordingBeforeAskingTheMonolith(t *testing.T) {
	t.Parallel()
	workspaceID := uuid.NewV7()
	access := &fakeAccess{ofMembers: map[member]meeting.MemberAccess{
		{workspaceID, host}: {Permissions: []meeting.Permission{meeting.PermissionHostMeetings}},
	}}
	meetings := &fakeMeetings{}

	_, err := meeting.NewStarter(access, meetings, tenOClock).
		Start(t.Context(), tokenOf(host), workspaceID, meeting.NoName, meeting.RecordingChoice{Recorded: false, Language: meeting.LanguageGerman})

	if !errors.Is(err, meeting.ErrLanguageWithoutRecording) {
		t.Errorf("got %v, want ErrLanguageWithoutRecording", err)
	}
	if access.asked != 0 {
		t.Errorf("the monolith was asked %d times, want 0", access.asked)
	}
	if len(meetings.kept) != 0 {
		t.Errorf("kept %d meetings, want none", len(meetings.kept))
	}
}
