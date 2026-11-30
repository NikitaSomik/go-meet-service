// Package monolith asks the monolith what Meet does not own: what a member may do in a
// workspace and what its plan allows a meeting.
package monolith

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"time"
	"uuid"

	"github.com/nikitasomik/go-meet-service/internal/meeting"
)

// The answer is a few hundred bytes; anything far larger is not the answer.
const answerAtMost = 64 << 10

// Access is the monolith's internal endpoint of a member's meeting access.
type Access struct {
	monolithURL   *url.URL
	serviceToken  string
	answersWithin time.Duration
	client        *http.Client
}

func NewAccess(monolithURL *url.URL, serviceToken string, answersWithin time.Duration) *Access {
	return &Access{
		monolithURL:   monolithURL,
		serviceToken:  serviceToken,
		answersWithin: answersWithin,
		client: &http.Client{
			// The endpoint does not redirect. Whatever does is not the monolith's answer,
			// and following it would carry the service token along.
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
	}
}

// OfMember returns what the member the token names may do in the workspace and what its
// plan allows a meeting. The monolith refusing the token is a meeting.ErrAccessTokenRefused;
// every other failure to learn it is a meeting.ErrAccessUnknown.
//
// An id that no workspace of the monolith can have is answered here, as the workspace
// that does not exist: the monolith's route takes only UUIDv7 and says 404 to the rest,
// which would read as the monolith failing.
func (a *Access) OfMember(ctx context.Context, workspaceID uuid.UUID, token meeting.AccessToken) (meeting.MemberAccess, error) {
	if !CanBeAWorkspace(workspaceID) {
		return meeting.MemberAccess{}, nil
	}

	asked := time.Now()
	access, err := a.askFor(ctx, workspaceID, token)
	if errors.Is(err, meeting.ErrAccessTokenRefused) {
		return meeting.MemberAccess{}, err
	}
	if err != nil {
		return meeting.MemberAccess{}, &meeting.AccessUnknownError{
			WorkspaceID: workspaceID,
			UserID:      token.UserID,
			Waited:      time.Since(asked).Round(time.Millisecond),
			Cause:       err,
		}
	}
	return access, nil
}

// CanBeAWorkspace holds for what the monolith's route requirement holds for: version 7 of the
// RFC 9562 variant.
func CanBeAWorkspace(id uuid.UUID) bool {
	const (
		version7       = 0x7
		rfc9562Variant = 0b10
	)
	return id[6]>>4 == version7 && id[8]>>6 == rfc9562Variant
}

func (a *Access) askFor(ctx context.Context, workspaceID uuid.UUID, token meeting.AccessToken) (meeting.MemberAccess, error) {
	ctx, cancel := context.WithTimeout(ctx, a.answersWithin)
	defer cancel()

	endpoint := a.monolithURL.JoinPath("internal", "v1", "workspaces", workspaceID.String(), "meeting-access")
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint.String(), http.NoBody)
	if err != nil {
		return meeting.MemberAccess{}, err
	}
	request.Header.Set("Authorization", "Bearer "+a.serviceToken)
	request.Header.Set("Member-Access-Token", token.Raw)
	request.Header.Set("Accept", "application/json")

	response, err := a.client.Do(request)
	if err != nil {
		return meeting.MemberAccess{}, err
	}
	defer func() { _ = response.Body.Close() }()

	if response.StatusCode == http.StatusUnauthorized && refusesMembersToken(io.LimitReader(response.Body, answerAtMost)) {
		return meeting.MemberAccess{}, fmt.Errorf("ask for user %d in workspace %s: %w", token.UserID, workspaceID, meeting.ErrAccessTokenRefused)
	}
	if response.StatusCode != http.StatusOK {
		return meeting.MemberAccess{}, fmt.Errorf("answered %d", response.StatusCode)
	}
	return accessFrom(io.LimitReader(response.Body, answerAtMost))
}

// refusesMembersToken tells the monolith refusing the member's token, which the member is
// told, from it refusing Meet's own service token, which answers 401 without a code and is
// Meet's misconfiguration.
func refusesMembersToken(body io.Reader) bool {
	var refusal struct {
		Errors []refusalError `json:"errors"`
	}
	decoder := json.NewDecoder(body)
	if err := decoder.Decode(&refusal); err != nil {
		return false
	}
	if _, err := decoder.Token(); !errors.Is(err, io.EOF) {
		return false
	}
	return slices.ContainsFunc(refusal.Errors, func(e refusalError) bool { return e.Code == "member_access_token_refused" })
}

type refusalError struct {
	Code string `json:"code"`
}

func accessFrom(body io.Reader) (meeting.MemberAccess, error) {
	var answer struct {
		Permissions *[]meeting.Permission `json:"permissions"`
		Limits      json.RawMessage       `json:"limits"`
	}
	decoder := json.NewDecoder(body)
	if err := decoder.Decode(&answer); err != nil {
		return meeting.MemberAccess{}, fmt.Errorf("read the answer: %w", err)
	}
	if _, err := decoder.Token(); !errors.Is(err, io.EOF) {
		return meeting.MemberAccess{}, errors.New("the answer is followed by something else")
	}
	if answer.Permissions == nil {
		return meeting.MemberAccess{}, errors.New("the answer has no permissions")
	}

	access := meeting.MemberAccess{Permissions: *answer.Permissions}
	if len(answer.Limits) == 0 {
		return meeting.MemberAccess{}, errors.New("the answer has no limits")
	}
	if bytes.Equal(answer.Limits, []byte("null")) {
		return access, nil
	}
	limits, err := limitsFrom(answer.Limits)
	if err != nil {
		return meeting.MemberAccess{}, err
	}
	access.Limits = &limits
	return access, nil
}

func limitsFrom(answered json.RawMessage) (meeting.Limits, error) {
	var limits struct {
		Participants int `json:"participants"`
		Minutes      int `json:"minutes"`
	}
	if err := json.Unmarshal(answered, &limits); err != nil {
		return meeting.Limits{}, fmt.Errorf("read the limits: %w", err)
	}
	if limits.Participants <= 0 || limits.Minutes <= 0 {
		return meeting.Limits{}, fmt.Errorf("limits of %d participants and %d minutes", limits.Participants, limits.Minutes)
	}
	return meeting.Limits{Participants: limits.Participants, Minutes: limits.Minutes}, nil
}
