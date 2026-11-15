package livekit_test

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"
	"uuid"

	"github.com/nikitasomik/go-meet-service/internal/livekit"
	"github.com/nikitasomik/go-meet-service/internal/meeting"
)

func webhooks() *livekit.Webhooks {
	return livekit.NewWebhooks(livekit.Server{APIKey: apiKey, APISecret: apiSecret})
}

// webhookOf is a webhook's body as LiveKit writes it: the event's name, the room, and
// fields Meet does not read.
func webhookOf(event, room string) []byte {
	return []byte(`{"event":"` + event + `","room":{"sid":"RM_x7Kq2LmP9aBc","name":"` + room + `","emptyTimeout":300,` +
		`"creationTime":"4161060000","numParticipants":0},"id":"EV_p3Nf8QzT1uVw","createdAt":"4161067200","aFieldOfALaterLiveKit":true}`)
}

// signatureOf signs a body as LiveKit does, by hand, so that what the tests expect does
// not come from the SDK that verifies it: a token signed with HS256 and the API secret,
// issued by the API key, carrying the body's SHA-256 in base64.
func signatureOf(body []byte, key, secret string, expires time.Time) string {
	digest := sha256.Sum256(body)
	return signedWithHS256(secret, map[string]any{
		"iss":    key,
		"nbf":    expires.Add(-5 * time.Minute).Unix(),
		"exp":    expires.Unix(),
		"sha256": base64.StdEncoding.EncodeToString(digest[:]),
	})
}

func signedWithHS256(secret string, claims map[string]any) string {
	signed := segmentOf(map[string]any{"alg": "HS256", "typ": "JWT"}) + "." + segmentOf(claims)
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(signed))
	return signed + "." + base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}

func segmentOf(segment map[string]any) string {
	encoded, err := json.Marshal(segment)
	if err != nil {
		panic(err)
	}
	return base64.RawURLEncoding.EncodeToString(encoded)
}

func inFiveMinutes() time.Time {
	return time.Now().Add(5 * time.Minute)
}

func TestFinishedRoomInTellsTheMeetingWhoseRoomASignedWebhookSaysHasFinished(t *testing.T) {
	t.Parallel()
	meetingID := uuid.NewV7()
	body := webhookOf("room_finished", meetingID.String())

	got, isOfAMeeting, err := webhooks().FinishedRoomIn(signatureOf(body, apiKey, apiSecret, inFiveMinutes()), body)
	if err != nil {
		t.Fatalf("FinishedRoomIn: %v", err)
	}

	if !isOfAMeeting || got != meetingID {
		t.Errorf("got %s, about a finished room: %t, want the meeting %s", got, isOfAMeeting, meetingID)
	}
}

func TestFinishedRoomInTellsOfNoMeetingForASignedWebhookAboutAnythingElse(t *testing.T) {
	t.Parallel()
	meetingID := uuid.NewV7().String()

	bodies := map[string][]byte{
		"a room that started":                  webhookOf("room_started", meetingID),
		"a participant who left":               webhookOf("participant_left", meetingID),
		"an event of a later LiveKit":          webhookOf("room_archived", meetingID),
		"a finished room named as no meeting":  webhookOf("room_finished", "a-room-someone-else-made"),
		"a finished room named in capitals":    webhookOf("room_finished", strings.ToUpper(meetingID)),
		"a finished room named without hyphen": webhookOf("room_finished", strings.ReplaceAll(meetingID, "-", "")),
		"a finished room without a name":       webhookOf("room_finished", ""),
		"a finished room without the room":     []byte(`{"event":"room_finished","id":"EV_p3Nf8QzT1uVw"}`),
	}
	for name, body := range bodies {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			got, isOfAMeeting, err := webhooks().FinishedRoomIn(signatureOf(body, apiKey, apiSecret, inFiveMinutes()), body)

			if err != nil || isOfAMeeting || got != (uuid.UUID{}) {
				t.Errorf("got %s, about a finished room: %t, %v, want no meeting and no error", got, isOfAMeeting, err)
			}
		})
	}
}

func TestFinishedRoomInRefusesAWebhookLiveKitsKeyDidNotSign(t *testing.T) {
	t.Parallel()
	body := webhookOf("room_finished", uuid.NewV7().String())
	digest := sha256.Sum256(body)
	bodysDigest := base64.StdEncoding.EncodeToString(digest[:])
	good := signatureOf(body, apiKey, apiSecret, inFiveMinutes())

	signatures := map[string]string{
		"no signature":                                         "",
		"something that is not a token":                        "room_finished",
		"a token signed with another secret":                   signatureOf(body, apiKey, "another-secret-of-32-bytes-for-tests", inFiveMinutes()),
		"a token of another key, signed with LiveKit's secret": signatureOf(body, "another-api-key", apiSecret, inFiveMinutes()),
		"a token signed for another body":                      signatureOf(webhookOf("room_finished", uuid.NewV7().String()), apiKey, apiSecret, inFiveMinutes()),
		"a token that expired":                                 signatureOf(body, apiKey, apiSecret, time.Now().Add(-time.Minute)),
		"a token that never expires":                           signedWithHS256(apiSecret, map[string]any{"iss": apiKey, "sha256": bodysDigest}),
		"a token that carries no digest of the body":           signedWithHS256(apiSecret, map[string]any{"iss": apiKey, "exp": inFiveMinutes().Unix()}),
		"an unsigned token": segmentOf(map[string]any{"alg": "none", "typ": "JWT"}) + "." +
			segmentOf(map[string]any{"iss": apiKey, "exp": inFiveMinutes().Unix(), "sha256": bodysDigest}) + ".",
		"a good token with its signature cut off": good[:strings.LastIndex(good, ".")+1],
		"a good token after the word Bearer":      "Bearer " + good,
	}
	for name, signature := range signatures {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			got, isOfAMeeting, err := webhooks().FinishedRoomIn(signature, body)

			if !errors.Is(err, meeting.ErrWebhookNotSigned) {
				t.Errorf("got %v, want meeting.ErrWebhookNotSigned", err)
			}
			if isOfAMeeting || got != (uuid.UUID{}) {
				t.Errorf("got the meeting %s from a webhook that is not signed", got)
			}
		})
	}
}

func TestFinishedRoomInRefusesASignedWebhookItCannotRead(t *testing.T) {
	t.Parallel()

	for name, body := range map[string][]byte{
		"not JSON":                    []byte(`room_finished`),
		"JSON that is no object":      []byte(`["room_finished"]`),
		"an event that is not a name": []byte(`{"event":{"name":"room_finished"}}`),
		"nothing":                     {},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			_, isOfAMeeting, err := webhooks().FinishedRoomIn(signatureOf(body, apiKey, apiSecret, inFiveMinutes()), body)

			if !errors.Is(err, meeting.ErrWebhookNotRead) || isOfAMeeting {
				t.Errorf("got a finished room: %t, %v, want meeting.ErrWebhookNotRead", isOfAMeeting, err)
			}
		})
	}
}
