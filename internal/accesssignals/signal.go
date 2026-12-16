package accesssignals

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"uuid"

	"github.com/nikitasomik/go-meet-service/internal/meeting"
)

// The type names of the signals Meet reads (monolith ADR 0046).
const (
	membershipEnded          = "workspace.membership_ended"
	memberPermissionsChanged = "workspace.member_permissions_changed"
	loggedOut                = "auth.logged_out"
)

var errNotASignal = errors.New("not a signal Meet reads")

// memberSignal names a member whose access in a workspace changed or ended.
type memberSignal struct {
	workspaceID uuid.UUID
	userID      meeting.UserID
}

// tokenSignal names an access token logged out, by its id.
type tokenSignal struct {
	tokenID string
}

// readSignal parses a delivery into a memberSignal or a tokenSignal. A field the body holds
// beside its own is ignored: the monolith only adds fields (monolith ADR 0046).
func readSignal(signalType string, body []byte) (any, error) {
	switch signalType {
	case membershipEnded, memberPermissionsChanged:
		return readMemberSignal(body)
	case loggedOut:
		return readTokenSignal(body)
	default:
		return nil, fmt.Errorf("%w: the type %q", errNotASignal, signalType)
	}
}

func readMemberSignal(body []byte) (memberSignal, error) {
	var fields struct {
		WorkspaceID *string `json:"workspace_id"`
		UserID      *int64  `json:"user_id"`
	}
	if err := decodeObject(body, &fields); err != nil {
		return memberSignal{}, err
	}
	if fields.WorkspaceID == nil || fields.UserID == nil {
		return memberSignal{}, fmt.Errorf("%w: workspace_id and user_id are required", errNotASignal)
	}
	workspaceID, err := uuid.Parse(*fields.WorkspaceID)
	if err != nil {
		return memberSignal{}, fmt.Errorf("%w: workspace_id is not a UUID", errNotASignal)
	}
	if *fields.UserID < 1 {
		return memberSignal{}, fmt.Errorf("%w: user_id is not a user's id", errNotASignal)
	}
	return memberSignal{workspaceID: workspaceID, userID: meeting.UserID(*fields.UserID)}, nil
}

func readTokenSignal(body []byte) (tokenSignal, error) {
	var fields struct {
		JTI *string `json:"jti"`
	}
	if err := decodeObject(body, &fields); err != nil {
		return tokenSignal{}, err
	}
	if fields.JTI == nil || *fields.JTI == "" {
		return tokenSignal{}, fmt.Errorf("%w: jti is required", errNotASignal)
	}
	return tokenSignal{tokenID: *fields.JTI}, nil
}

// decodeObject decodes one JSON object and nothing after it; its errors name the field, not
// its value.
func decodeObject(body []byte, fields any) error {
	trimmed := bytes.TrimSpace(body)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return fmt.Errorf("%w: the body is not a JSON object", errNotASignal)
	}
	if err := json.Unmarshal(trimmed, fields); err != nil {
		return fmt.Errorf("%w: %w", errNotASignal, err)
	}
	return nil
}
