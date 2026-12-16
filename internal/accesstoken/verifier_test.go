package accesstoken_test

import (
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/nikitasomik/go-meet-service/internal/accesstoken"
	"github.com/nikitasomik/go-meet-service/internal/meeting"
)

func tenOClock() time.Time {
	return time.Date(2126, time.November, 14, 10, 0, 0, 0, time.UTC)
}

func TestVerifyGivesTheTokenAsSentWithItsIDUserAndExpiry(t *testing.T) {
	t.Parallel()
	key := newSigningKey(t)
	expiresAt := tenOClock().Add(15 * time.Minute)
	token := signRS256(t, key, map[string]any{"sub": "7", "jti": "a1b2", "exp": expiresAt.Unix()})

	got, err := accesstoken.NewVerifier(&key.PublicKey, tenOClock).Verify(token)
	if err != nil {
		t.Fatalf("Verify: %v", err)
	}

	want := meeting.AccessToken{Raw: token, ID: "a1b2", UserID: 7, ExpiresAt: expiresAt}
	if got.Raw != want.Raw || got.ID != want.ID || got.UserID != want.UserID || !got.ExpiresAt.Equal(want.ExpiresAt) {
		t.Errorf("got %#v, want %#v", got, want)
	}
}

func TestVerifyRefusesATokenAtItsExpiry(t *testing.T) {
	t.Parallel()
	key := newSigningKey(t)
	token := signRS256(t, key, map[string]any{"sub": "7", "exp": tenOClock().Unix()})

	got, err := accesstoken.NewVerifier(&key.PublicKey, tenOClock).Verify(token)

	if !errors.Is(err, accesstoken.ErrInvalid) {
		t.Errorf("got %v, want accesstoken.ErrInvalid", err)
	}
	if got != (meeting.AccessToken{}) {
		t.Errorf("got %#v beside the error, want no token", got)
	}
}

func newSigningKey(t *testing.T) *rsa.PrivateKey {
	t.Helper()

	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("generate a signing key: %v", err)
	}
	return key
}

// signRS256 builds the token by hand, so that what the tests expect does not come from
// the library Meet verifies with.
func signRS256(t *testing.T, key *rsa.PrivateKey, claims map[string]any) string {
	t.Helper()

	signed := encodeSegment(t, map[string]any{"typ": "JWT", "alg": "RS256"}) + "." + encodeSegment(t, claims)
	digest := sha256.Sum256([]byte(signed))
	signature, err := rsa.SignPKCS1v15(rand.Reader, key, crypto.SHA256, digest[:])
	if err != nil {
		t.Fatalf("sign the token: %v", err)
	}
	return signed + "." + base64.RawURLEncoding.EncodeToString(signature)
}

func encodeSegment(t *testing.T, segment map[string]any) string {
	t.Helper()

	encoded, err := json.Marshal(segment)
	if err != nil {
		t.Fatalf("encode a token segment: %v", err)
	}
	return base64.RawURLEncoding.EncodeToString(encoded)
}
