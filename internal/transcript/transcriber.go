// Package transcript hands a meeting's recording over to Transcript.
package transcript

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"time"

	"github.com/nikitasomik/go-meet-service/internal/meeting"
)

// refusalReadUpTo is how much of a refusal is kept for the log.
const refusalReadUpTo = 1024

// Transcriber is Transcript's internal endpoint of the recordings.
type Transcriber struct {
	endpoint        string
	recordingsToken string
	client          *http.Client
}

func NewTranscriber(transcriptURL *url.URL, recordingsToken string, answersWithin time.Duration) *Transcriber {
	return &Transcriber{
		endpoint:        transcriptURL.JoinPath("internal", "v1", "recordings").String(),
		recordingsToken: recordingsToken,
		client: &http.Client{
			Timeout: answersWithin,
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			},
		},
	}
}

func (t *Transcriber) Take(ctx context.Context, recording meeting.Recording) error {
	body, err := json.Marshal(handOverOf(recording))
	if err != nil {
		return fmt.Errorf("write the recording of meeting %s: %w", recording.MeetingID, err)
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, t.endpoint, bytes.NewReader(body))
	if err != nil {
		return fmt.Errorf("write the recording of meeting %s: %w", recording.MeetingID, err)
	}
	request.Header.Set("Authorization", "Bearer "+t.recordingsToken)
	request.Header.Set("Content-Type", "application/json")

	asked := time.Now()
	response, err := t.client.Do(request)
	waited := time.Since(asked).Round(time.Millisecond)
	if err != nil {
		return fmt.Errorf("%w, asked for %s: %w", meeting.ErrTranscriberUnavailable, waited, err)
	}
	defer func() { _ = response.Body.Close() }()

	switch response.StatusCode {
	case http.StatusAccepted:
		return nil
	case http.StatusBadGateway, http.StatusServiceUnavailable, http.StatusGatewayTimeout:
		return fmt.Errorf("%w: it answered %d in %s", meeting.ErrTranscriberUnavailable, response.StatusCode, waited)
	default:
		// The status alone still says that it refused, so a body that breaks off is no error.
		said, _ := io.ReadAll(io.LimitReader(response.Body, refusalReadUpTo))
		return fmt.Errorf("%w: it answered %d in %s: %s", meeting.ErrRecordingRefused, response.StatusCode, waited, said)
	}
}

type handOver struct {
	MeetingID   string          `json:"meeting_id"`
	WorkspaceID string          `json:"workspace_id"`
	Language    *string         `json:"language"`
	Tracks      []finishedTrack `json:"tracks"`
	LostUserIDs []int64         `json:"lost_user_ids"`
}

type finishedTrack struct {
	UserID    int64     `json:"user_id"`
	Key       string    `json:"key"`
	StartedAt time.Time `json:"started_at"`
}

func handOverOf(recording meeting.Recording) handOver {
	// Transcript refuses a null in place of an empty array.
	body := handOver{
		MeetingID:   recording.MeetingID.String(),
		WorkspaceID: recording.WorkspaceID.String(),
		Tracks:      []finishedTrack{},
		LostUserIDs: []int64{},
	}
	if recording.Language != meeting.NoLanguage {
		code := string(recording.Language)
		body.Language = &code
	}
	for _, track := range recording.FinishedTracks() {
		body.Tracks = append(body.Tracks, finishedTrack{UserID: int64(track.UserID), Key: track.File.Key, StartedAt: track.File.BeganAt.UTC()})
	}
	for _, userID := range recording.LostUserIDs() {
		body.LostUserIDs = append(body.LostUserIDs, int64(userID))
	}
	return body
}
