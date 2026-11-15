package livekit_test

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"
	"uuid"

	lkproto "github.com/livekit/protocol/livekit"
	"google.golang.org/protobuf/proto"

	"github.com/nikitasomik/go-meet-service/internal/livekit"
	"github.com/nikitasomik/go-meet-service/internal/meeting"
)

const (
	apiKey    = "meet-api-key-for-tests"
	apiSecret = "meet-api-secret-for-tests-of-32-bytes"

	// Long enough for a loopback answer under the race detector.
	answersWithin = 2 * time.Second
)

func openMeeting(limits *meeting.Limits) meeting.Meeting {
	return meeting.Meeting{
		ID: uuid.NewV7(), WorkspaceID: uuid.NewV7(), CreatorID: 7,
		Status: meeting.StatusOpen, Limits: limits,
		CreatedAt: time.Date(2026, time.November, 14, 10, 0, 0, 0, time.UTC),
	}
}

// fakeLiveKit plays LiveKit's room service and remembers what it was asked to create and
// to delete. It has no rooms but those in existing.
type fakeLiveKit struct {
	server *httptest.Server

	mu       sync.Mutex
	created  []*lkproto.CreateRoomRequest
	deleted  []*lkproto.DeleteRoomRequest
	existing map[string]bool
	bearers  []string
	whatever http.HandlerFunc
}

func newFakeLiveKit(t *testing.T) *fakeLiveKit {
	t.Helper()

	fake := &fakeLiveKit{}
	fake.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fake.mu.Lock()
		whatever := fake.whatever
		fake.mu.Unlock()
		if whatever != nil {
			whatever(w, r)
			return
		}
		body, err := io.ReadAll(r.Body)
		if err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		if r.Method == http.MethodPost && r.URL.Path == "/twirp/livekit.RoomService/DeleteRoom" {
			fake.deleteRoom(w, r, body)
			return
		}
		if r.Method != http.MethodPost || r.URL.Path != "/twirp/livekit.RoomService/CreateRoom" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		asked := &lkproto.CreateRoomRequest{}
		if err := proto.Unmarshal(body, asked); err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		fake.mu.Lock()
		fake.created = append(fake.created, asked)
		fake.bearers = append(fake.bearers, strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer "))
		fake.mu.Unlock()

		room, err := proto.Marshal(&lkproto.Room{Name: asked.GetName(), MaxParticipants: asked.GetMaxParticipants()})
		if err != nil {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/protobuf")
		_, _ = w.Write(room)
	}))
	t.Cleanup(fake.server.Close)
	return fake
}

// deleteRoom answers as LiveKit does: an empty message for a room that was there, and
// Twirp's not_found for one that was not.
func (f *fakeLiveKit) deleteRoom(w http.ResponseWriter, r *http.Request, body []byte) {
	asked := &lkproto.DeleteRoomRequest{}
	if err := proto.Unmarshal(body, asked); err != nil {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	f.mu.Lock()
	f.deleted = append(f.deleted, asked)
	f.bearers = append(f.bearers, strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer "))
	exists := f.existing[asked.GetRoom()]
	delete(f.existing, asked.GetRoom())
	f.mu.Unlock()

	if !exists {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte(`{"code":"not_found","msg":"requested room does not exist"}`))
		return
	}
	w.Header().Set("Content-Type", "application/protobuf")
}

func (f *fakeLiveKit) answersEveryCallWith(handler http.HandlerFunc) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.whatever = handler
}

func (f *fakeLiveKit) rooms(t *testing.T, answersWithin time.Duration) *livekit.Rooms {
	t.Helper()

	address, err := url.Parse(f.server.URL)
	if err != nil {
		t.Fatalf("LiveKit's URL: %v", err)
	}
	return livekit.NewRooms(livekit.Server{
		URL:       address,
		PublicURL: &url.URL{Scheme: "wss", Host: "livekit.example.com"},
		APIKey:    apiKey,
		APISecret: apiSecret,
	}, answersWithin)
}

func TestOpenCreatesARoomNamedByTheMeetingAndBoundedByItsLimit(t *testing.T) {
	t.Parallel()

	cases := map[string]struct {
		limits              *meeting.Limits
		wantMaxParticipants uint32
	}{
		"a meeting with limits": {&meeting.Limits{Participants: 10, Minutes: 120}, 10},
		// LiveKit reads a maximum of zero as no maximum.
		"a meeting without limits": {nil, 0},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			fake := newFakeLiveKit(t)
			of := openMeeting(c.limits)

			if err := fake.rooms(t, answersWithin).Open(t.Context(), of); err != nil {
				t.Fatalf("Open: %v", err)
			}

			if len(fake.created) != 1 {
				t.Fatalf("LiveKit was asked for %d rooms, want 1", len(fake.created))
			}
			want := &lkproto.CreateRoomRequest{Name: of.ID.String(), MaxParticipants: c.wantMaxParticipants}
			if !proto.Equal(fake.created[0], want) {
				t.Errorf("LiveKit was asked for %v, want %v", fake.created[0], want)
			}
			claims := claimsOfTokenSignedWith(t, fake.bearers[0], apiSecret)
			if claims["iss"] != apiKey || !reflect.DeepEqual(claims["video"], map[string]any{"roomCreate": true}) {
				t.Errorf("LiveKit was asked with the claims %v, want Meet's key and the one grant to create rooms", claims)
			}
		})
	}
}

func TestOpenSaysTheRoomWasNotOpenedWhenLiveKitDoesNotOpenIt(t *testing.T) {
	t.Parallel()

	failures := map[string]http.HandlerFunc{
		"answers 500":             func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusInternalServerError) },
		"refuses Meet's key":      func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusUnauthorized) },
		"answers what is no room": func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(`<html>maintenance</html>`)) },
	}
	for name, failure := range failures {
		t.Run("LiveKit "+name, func(t *testing.T) {
			t.Parallel()
			fake := newFakeLiveKit(t)
			fake.answersEveryCallWith(failure)

			of := openMeeting(nil)

			err := fake.rooms(t, answersWithin).Open(t.Context(), of)

			if !errors.Is(err, meeting.ErrRoomNotOpened) {
				t.Errorf("got %v, want meeting.ErrRoomNotOpened", err)
			}
			var notOpened *meeting.RoomNotOpenedError
			if !errors.As(err, &notOpened) || notOpened.MeetingID != of.ID || notOpened.Cause == "" {
				t.Errorf("got %#v, want it to name the meeting and say what LiveKit answered", err)
			}
		})
	}

	t.Run("LiveKit is silent past the timeout", func(t *testing.T) {
		t.Parallel()
		fake := newFakeLiveKit(t)
		fake.answersEveryCallWith(func(_ http.ResponseWriter, r *http.Request) {
			// The server notices that the client has gone only once the body is read.
			_, _ = io.Copy(io.Discard, r.Body)
			<-r.Context().Done()
		})

		err := fake.rooms(t, 50*time.Millisecond).Open(t.Context(), openMeeting(nil))

		if !errors.Is(err, meeting.ErrRoomNotOpened) {
			t.Errorf("got %v, want meeting.ErrRoomNotOpened", err)
		}
	})

	t.Run("LiveKit is down", func(t *testing.T) {
		t.Parallel()
		fake := newFakeLiveKit(t)
		rooms := fake.rooms(t, answersWithin)
		fake.server.Close()

		err := rooms.Open(t.Context(), openMeeting(nil))

		if !errors.Is(err, meeting.ErrRoomNotOpened) {
			t.Errorf("got %v, want meeting.ErrRoomNotOpened", err)
		}
	})
}

func TestOpenAsksLiveKitForNoRoomWithALimitThatIsNotOne(t *testing.T) {
	t.Parallel()

	for name, participants := range map[string]int{"no participants": 0, "fewer than none": -3, "more than LiveKit counts": 1 << 32} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			fake := newFakeLiveKit(t)

			err := fake.rooms(t, answersWithin).Open(t.Context(), openMeeting(&meeting.Limits{Participants: participants, Minutes: 40}))

			if err == nil || errors.Is(err, meeting.ErrRoomNotOpened) {
				t.Errorf("got %v, want an error that is not LiveKit's failure to open the room", err)
			}
			if len(fake.created) != 0 {
				t.Errorf("LiveKit was asked for %d rooms, want none", len(fake.created))
			}
		})
	}
}

func TestEntryForIssuesATokenOfTheUserForTheRoomOfTheMeetingOnly(t *testing.T) {
	t.Parallel()
	fake := newFakeLiveKit(t)
	joined := openMeeting(&meeting.Limits{Participants: 10, Minutes: 120})

	before := time.Now()
	entry, err := fake.rooms(t, answersWithin).EntryFor(joined, 8)
	after := time.Now()
	if err != nil {
		t.Fatalf("EntryFor: %v", err)
	}

	if entry.MeetingID != joined.ID || entry.URL != "wss://livekit.example.com" {
		t.Errorf("got an entry to %s at %q, want to %s at wss://livekit.example.com", entry.MeetingID, entry.URL, joined.ID)
	}
	claims := claimsOfTokenSignedWith(t, entry.Token, apiSecret)
	if claims["iss"] != apiKey {
		t.Errorf("got issuer %v, want Meet's API key", claims["iss"])
	}
	if claims["sub"] != "8" || claims["identity"] != "8" {
		t.Errorf("got subject %v and identity %v, want the user's id, 8, as both", claims["sub"], claims["identity"])
	}
	wantGrants := map[string]any{"roomJoin": true, "room": joined.ID.String()}
	if !reflect.DeepEqual(claims["video"], wantGrants) {
		t.Errorf("got grants %v, want only %v", claims["video"], wantGrants)
	}
	expires, isNumber := claims["exp"].(float64)
	earliest, latest := before.Add(10*time.Minute).Unix(), after.Add(10*time.Minute).Unix()
	if !isNumber || int64(expires) < earliest || int64(expires) > latest {
		t.Errorf("got expiry %v, want ten minutes from now, between %d and %d", claims["exp"], earliest, latest)
	}
	if len(fake.created) != 0 {
		t.Errorf("LiveKit was asked %d times, want a token issued without asking it", len(fake.created))
	}
}

func TestEntryForIssuesATokenAnotherSecretDoesNotVerify(t *testing.T) {
	t.Parallel()
	fake := newFakeLiveKit(t)

	entry, err := fake.rooms(t, answersWithin).EntryFor(openMeeting(nil), 8)
	if err != nil {
		t.Fatalf("EntryFor: %v", err)
	}

	if _, isSigned := signedPartVerifiedWith(entry.Token, "another-secret-of-32-bytes-for-tests"); isSigned {
		t.Error("the token verifies with a secret that is not LiveKit's")
	}
}

// claimsOfTokenSignedWith verifies the token's HS256 signature by hand and decodes its
// claims, so that what the tests expect does not come from the SDK that issued it.
func claimsOfTokenSignedWith(t *testing.T, token, secret string) map[string]any {
	t.Helper()

	payload, isSigned := signedPartVerifiedWith(token, secret)
	if !isSigned {
		t.Fatalf("the token %q is not one signed with HS256 and the secret", token)
	}
	decoded, err := base64.RawURLEncoding.DecodeString(payload)
	if err != nil {
		t.Fatalf("decode the token's claims: %v", err)
	}
	var claims map[string]any
	if err := json.Unmarshal(decoded, &claims); err != nil {
		t.Fatalf("read the token's claims: %v", err)
	}
	return claims
}

func signedPartVerifiedWith(token, secret string) (payload string, isSigned bool) {
	segments := strings.Split(token, ".")
	if len(segments) != 3 {
		return "", false
	}
	header, err := base64.RawURLEncoding.DecodeString(segments[0])
	if err != nil || !strings.Contains(string(header), `"alg":"HS256"`) {
		return "", false
	}
	signature, err := base64.RawURLEncoding.DecodeString(segments[2])
	if err != nil {
		return "", false
	}
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(segments[0] + "." + segments[1]))
	return segments[1], hmac.Equal(signature, mac.Sum(nil))
}

func TestCloseDeletesTheRoomNamedByTheMeeting(t *testing.T) {
	t.Parallel()
	fake := newFakeLiveKit(t)
	of := openMeeting(&meeting.Limits{Participants: 10, Minutes: 120})
	fake.existing = map[string]bool{of.ID.String(): true}

	if err := fake.rooms(t, answersWithin).Close(t.Context(), of); err != nil {
		t.Fatalf("Close: %v", err)
	}

	if len(fake.deleted) != 1 {
		t.Fatalf("LiveKit was asked to delete %d rooms, want 1", len(fake.deleted))
	}
	if want := (&lkproto.DeleteRoomRequest{Room: of.ID.String()}); !proto.Equal(fake.deleted[0], want) {
		t.Errorf("LiveKit was asked to delete %v, want %v", fake.deleted[0], want)
	}
	claims := claimsOfTokenSignedWith(t, fake.bearers[0], apiSecret)
	if claims["iss"] != apiKey || !reflect.DeepEqual(claims["video"], map[string]any{"roomCreate": true}) {
		t.Errorf("LiveKit was asked with the claims %v, want Meet's key and the one grant LiveKit deletes rooms for", claims)
	}
}

func TestCloseTakesARoomThatIsNotThereForClosed(t *testing.T) {
	t.Parallel()
	fake := newFakeLiveKit(t)

	err := fake.rooms(t, answersWithin).Close(t.Context(), openMeeting(nil))

	if err != nil {
		t.Errorf("got %v, want no error: LiveKit has closed the room by itself", err)
	}
	if len(fake.deleted) != 1 {
		t.Errorf("LiveKit was asked to delete %d rooms, want 1", len(fake.deleted))
	}
}

func TestCloseSaysTheRoomWasNotClosedWhenLiveKitDoesNotCloseIt(t *testing.T) {
	t.Parallel()

	failures := map[string]http.HandlerFunc{
		"answers 500":        func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusInternalServerError) },
		"refuses Meet's key": func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusUnauthorized) },
		// A 404 that is not LiveKit's own: a proxy, or another service at that address.
		"is not at that address": func(w http.ResponseWriter, _ *http.Request) { http.NotFound(w, nil) },
		"answers what is no answer of its own": func(w http.ResponseWriter, _ *http.Request) {
			_, _ = w.Write([]byte(`<html>maintenance</html>`))
		},
	}
	for name, failure := range failures {
		t.Run("LiveKit "+name, func(t *testing.T) {
			t.Parallel()
			fake := newFakeLiveKit(t)
			fake.answersEveryCallWith(failure)
			of := openMeeting(nil)

			err := fake.rooms(t, answersWithin).Close(t.Context(), of)

			if !errors.Is(err, meeting.ErrRoomNotClosed) {
				t.Errorf("got %v, want meeting.ErrRoomNotClosed", err)
			}
			var notClosed *meeting.RoomNotClosedError
			if !errors.As(err, &notClosed) || notClosed.MeetingID != of.ID || notClosed.Cause == "" {
				t.Errorf("got %#v, want it to name the meeting and say what LiveKit answered", err)
			}
		})
	}

	t.Run("LiveKit is silent past the timeout", func(t *testing.T) {
		t.Parallel()
		fake := newFakeLiveKit(t)
		fake.answersEveryCallWith(func(_ http.ResponseWriter, r *http.Request) {
			_, _ = io.Copy(io.Discard, r.Body)
			<-r.Context().Done()
		})

		err := fake.rooms(t, 50*time.Millisecond).Close(t.Context(), openMeeting(nil))

		if !errors.Is(err, meeting.ErrRoomNotClosed) {
			t.Errorf("got %v, want meeting.ErrRoomNotClosed", err)
		}
	})

	t.Run("LiveKit is down", func(t *testing.T) {
		t.Parallel()
		fake := newFakeLiveKit(t)
		rooms := fake.rooms(t, answersWithin)
		fake.server.Close()

		err := rooms.Close(t.Context(), openMeeting(nil))

		if !errors.Is(err, meeting.ErrRoomNotClosed) {
			t.Errorf("got %v, want meeting.ErrRoomNotClosed", err)
		}
	})
}
