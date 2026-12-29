package postgres_test

import (
	"context"
	"slices"
	"testing"
	"time"
	"uuid"

	"github.com/nikitasomik/go-meet-service/internal/meeting"
	"github.com/nikitasomik/go-meet-service/internal/postgres"
)

func TestOfWorkspaceGivesTheLastStartedFirstAPageAtATime(t *testing.T) {
	t.Parallel()
	meetings := postgres.NewMeetings(migratedDatabase(t), holdsWaitAtMost)
	workspaceID := uuid.NewV7()
	add := func(name meeting.Name, startedAfter time.Duration) meeting.Meeting {
		added := openMeeting(nil)
		added.WorkspaceID, added.Name, added.CreatedAt = workspaceID, name, added.CreatedAt.Add(startedAfter)
		if err := meetings.Add(t.Context(), added); err != nil {
			t.Fatalf("Add: %v", err)
		}
		return added
	}
	// Added out of order; "third" and "fourth" start at the same moment.
	add("second", time.Minute)
	add("first", 0)
	add("third", 2*time.Minute)
	add("fourth", 2*time.Minute)
	ended := add("fifth", 3*time.Minute)
	if _, err := meetings.HoldToEnd(t.Context(), ended.ID, func(_ context.Context, held meeting.Meeting) (meeting.Meeting, error) {
		return held.End(held.CreatedAt.Add(time.Minute))
	}); err != nil {
		t.Fatalf("HoldToEnd: %v", err)
	}
	if err := meetings.Add(t.Context(), openMeeting(nil)); err != nil {
		t.Fatalf("Add to another workspace: %v", err)
	}

	cases := map[string]struct {
		workspaceID uuid.UUID
		status      meeting.Status
		page        meeting.Page
		want        []meeting.Name
		wantTotal   int
	}{
		"all on one page":       {workspaceID, meeting.AnyStatus, meeting.Page{Number: 1, Size: 20}, []meeting.Name{"fifth", "fourth", "third", "second", "first"}, 5},
		"the first page of two": {workspaceID, meeting.AnyStatus, meeting.Page{Number: 1, Size: 2}, []meeting.Name{"fifth", "fourth"}, 5},
		"the last, partly full": {workspaceID, meeting.AnyStatus, meeting.Page{Number: 3, Size: 2}, []meeting.Name{"first"}, 5},
		"past the last":         {workspaceID, meeting.AnyStatus, meeting.Page{Number: 4, Size: 2}, nil, 5},
		"the open ones":         {workspaceID, meeting.StatusOpen, meeting.Page{Number: 1, Size: 3}, []meeting.Name{"fourth", "third", "second"}, 4},
		"the ended ones":        {workspaceID, meeting.StatusEnded, meeting.Page{Number: 1, Size: 20}, []meeting.Name{"fifth"}, 1},
		"a workspace with none": {uuid.NewV7(), meeting.AnyStatus, meeting.Page{Number: 1, Size: 20}, nil, 0},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			got, err := meetings.OfWorkspace(t.Context(), c.workspaceID, c.status, c.page)
			if err != nil {
				t.Fatalf("OfWorkspace: %v", err)
			}

			var names []meeting.Name
			for _, listed := range got.Meetings {
				names = append(names, listed.Name)
			}
			if !slices.Equal(names, c.want) || got.Total != c.wantTotal {
				t.Errorf("got %v of %d, want %v of %d", names, got.Total, c.want, c.wantTotal)
			}
		})
	}
}
