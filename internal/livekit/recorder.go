package livekit

import (
	"context"
	"fmt"
	"time"
	"uuid"

	lkproto "github.com/livekit/protocol/livekit"
	lksdk "github.com/livekit/server-sdk-go/v2"

	"github.com/nikitasomik/go-meet-service/internal/meeting"
)

// Recorder records tracks with LiveKit's Egress, which writes each into the storage of its
// own configuration: Meet holds no key of the storage and names only the file.
type Recorder struct {
	client       *lksdk.EgressClient
	startsWithin time.Duration
	listsWithin  time.Duration
}

// NewRecorder takes how long LiveKit is waited for to start a recording, which takes it
// longer than an answer from what it knows, and to list those of a room.
func NewRecorder(server Server, startsWithin, listsWithin time.Duration) *Recorder {
	return &Recorder{
		client:       lksdk.NewEgressClient(server.URL.String(), server.APIKey, server.APISecret),
		startsWithin: startsWithin,
		listsWithin:  listsWithin,
	}
}

// Record asks for a track egress into a file named by the meeting and the track, to which
// Egress adds its extension.
func (r *Recorder) Record(ctx context.Context, track meeting.RecordedTrack) error {
	ctx, cancel := context.WithTimeout(ctx, r.startsWithin)
	defer cancel()
	asked := time.Now()
	_, err := r.client.StartTrackEgress(ctx, &lkproto.TrackEgressRequest{
		RoomName: track.MeetingID.String(),
		TrackId:  string(track.ID),
		Output: &lkproto.TrackEgressRequest_File{File: &lkproto.DirectFileOutput{
			Filepath:        "recordings/" + track.MeetingID.String() + "/" + string(track.ID),
			DisableManifest: true,
		}},
	})
	if err != nil {
		return fmt.Errorf("%w, asked for %s: %s", meeting.ErrTrackNotRecorded, time.Since(asked).Round(time.Millisecond), err.Error())
	}
	return nil
}

// RecordingsOf lists the egresses of the meeting's room; LiveKit keeps one that has ended
// for 24 hours.
func (r *Recorder) RecordingsOf(ctx context.Context, meetingID uuid.UUID) ([]meeting.RoomRecording, error) {
	ctx, cancel := context.WithTimeout(ctx, r.listsWithin)
	defer cancel()
	asked := time.Now()
	var recordings []meeting.RoomRecording
	page := &lkproto.ListEgressRequest{RoomName: meetingID.String()}
	for {
		listed, err := r.client.ListEgress(ctx, page)
		if err != nil {
			return nil, fmt.Errorf("%w, asked for %s: %s", meeting.ErrRecordingsNotListed, time.Since(asked).Round(time.Millisecond), err.Error())
		}
		for _, egress := range listed.GetItems() {
			recordings = append(recordings, recordingIn(egress))
		}
		if listed.GetNextPageToken().GetToken() == "" {
			return recordings, nil
		}
		page.PageToken = listed.GetNextPageToken()
	}
}

func recordingIn(egress *lkproto.EgressInfo) meeting.RoomRecording {
	recording := meeting.RoomRecording{TrackID: meeting.TrackID(egress.GetTrack().GetTrackId())}
	switch egress.GetStatus() {
	case lkproto.EgressStatus_EGRESS_STARTING, lkproto.EgressStatus_EGRESS_ACTIVE, lkproto.EgressStatus_EGRESS_ENDING:
		recording.Status = meeting.RoomRecordingRunning
	case lkproto.EgressStatus_EGRESS_COMPLETE, lkproto.EgressStatus_EGRESS_LIMIT_REACHED:
		file, isThere := fileIn(egress)
		if !isThere {
			recording.Status, recording.Failure = meeting.RoomRecordingFailed, egress.GetStatus().String()+" without a file"
			break
		}
		recording.Status, recording.File = meeting.RoomRecordingFinished, file
	case lkproto.EgressStatus_EGRESS_FAILED, lkproto.EgressStatus_EGRESS_ABORTED:
		recording.Status, recording.Failure = meeting.RoomRecordingFailed, egress.GetStatus().String()+": "+egress.GetError()
	}
	return recording
}

// fileIn reads the one file of a track egress. One that never began holds no audio that
// could be placed in the meeting.
func fileIn(egress *lkproto.EgressInfo) (file meeting.RecordedFile, isThere bool) {
	for _, written := range egress.GetFileResults() {
		if written.GetFilename() != "" && written.GetStartedAt() > 0 {
			return meeting.RecordedFile{Key: written.GetFilename(), BeganAt: time.Unix(0, written.GetStartedAt())}, true
		}
	}
	return meeting.RecordedFile{}, false
}
