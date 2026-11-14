package meeting

import (
	"errors"
	"fmt"
	"slices"
	"time"
	"uuid"
)

// ErrAccessUnknown says the monolith did not answer what a member may do: it was down,
// slow, or said something Meet does not understand. Meet then refuses; it never guesses.
var ErrAccessUnknown = errors.New("the monolith did not say what the member may do")

// AccessUnknownError is an ErrAccessUnknown with what was asked and how long the monolith
// was waited for, for whoever logs the refusal.
type AccessUnknownError struct {
	WorkspaceID uuid.UUID
	UserID      UserID
	Waited      time.Duration
	Cause       error
}

func (e *AccessUnknownError) Error() string {
	return fmt.Sprintf(
		"ask the monolith for the meeting access of user %d in workspace %s, for %s: %s: %s",
		e.UserID, e.WorkspaceID, e.Waited, ErrAccessUnknown, e.Cause,
	)
}

func (e *AccessUnknownError) Unwrap() []error {
	return []error{ErrAccessUnknown, e.Cause}
}

type UserID int64

type Permission string

const (
	PermissionView         Permission = "view"
	PermissionHostMeetings Permission = "host_meetings"
)

// Limits are what the workspace's plan allows one meeting.
type Limits struct {
	Participants int
	Minutes      int
}

// MemberAccess is the monolith's answer about one user in one workspace. Someone who is
// not a member, or a workspace that does not exist, has no permissions.
type MemberAccess struct {
	Permissions []Permission
	// Limits is nil while the plan does not bound meetings.
	Limits *Limits
}

func (a MemberAccess) IsOfAMember() bool {
	return len(a.Permissions) > 0
}

func (a MemberAccess) Allows(permission Permission) bool {
	return slices.Contains(a.Permissions, permission)
}
