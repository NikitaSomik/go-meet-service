package meeting

import (
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"time"
	"uuid"
)

// ErrAccessUnknown says the monolith did not answer what a member may do: it was down,
// slow, or said something Meet does not understand. Meet then refuses; it never guesses.
var ErrAccessUnknown = errors.New("the monolith did not say what the member may do")

// ErrAccessTokenRefused says the monolith refused the member's access token although Meet
// verified it: the member logged out, or the token is not one the monolith takes.
var ErrAccessTokenRefused = errors.New("the monolith refused the member's access token")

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

// AccessToken is a member's access token that Meet has verified: the token as the browser
// sent it, which the monolith is asked with, its id, the user it names and when it expires.
type AccessToken struct {
	Raw string
	// ID is the token's "jti", by which the monolith names a token logged out.
	ID        string
	UserID    UserID
	ExpiresAt time.Time
}

// String names the token's user and not the token, so that a token printed or logged by
// mistake does not land where anyone who reads it could use it.
func (t AccessToken) String() string {
	return fmt.Sprintf("the access token of user %d", t.UserID)
}

// LogValue keeps the token out of a log as String does: a JSON handler would otherwise
// write every field.
func (t AccessToken) LogValue() slog.Value {
	return slog.StringValue(t.String())
}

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
