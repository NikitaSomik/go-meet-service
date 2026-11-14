package meeting

import (
	"errors"
	"slices"
)

// ErrAccessUnknown says the monolith did not answer what a member may do: it was down,
// slow, or said something Meet does not understand. Meet then refuses; it never guesses.
var ErrAccessUnknown = errors.New("the monolith did not say what the member may do")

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
