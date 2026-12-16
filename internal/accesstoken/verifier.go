// Package accesstoken verifies the monolith's access token and reads the user it names.
package accesstoken

import (
	"crypto/rsa"
	"errors"
	"fmt"
	"strconv"
	"time"

	"github.com/golang-jwt/jwt/v5"

	"github.com/nikitasomik/go-meet-service/internal/meeting"
)

// ErrInvalid covers every token Meet does not take: forged, expired, without an expiry,
// signed with anything but RS256, or naming no user.
var ErrInvalid = errors.New("the access token is not a valid one")

type Verifier struct {
	publicKey *rsa.PublicKey
	parser    *jwt.Parser
}

func NewVerifier(publicKey *rsa.PublicKey, now func() time.Time) *Verifier {
	return &Verifier{
		publicKey: publicKey,
		parser: jwt.NewParser(
			// Only the algorithm the monolith signs with: a token that picks its own, such as
			// HS256 with the public key as the secret, is refused before any key is used.
			jwt.WithValidMethods([]string{jwt.SigningMethodRS256.Alg()}),
			jwt.WithExpirationRequired(),
			jwt.WithTimeFunc(now),
		),
	}
}

// Verify returns the token with its id in `jti`, the user it names in `sub` and its expiry,
// once its signature and expiry hold.
func (v *Verifier) Verify(token string) (meeting.AccessToken, error) {
	var claims jwt.RegisteredClaims
	if _, err := v.parser.ParseWithClaims(token, &claims, func(*jwt.Token) (any, error) { return v.publicKey, nil }); err != nil {
		return meeting.AccessToken{}, fmt.Errorf("%w: %w", ErrInvalid, err)
	}

	userID, err := strconv.ParseUint(claims.Subject, 10, 63)
	if err != nil || userID == 0 {
		return meeting.AccessToken{}, fmt.Errorf("%w: its sub is not a user id", ErrInvalid)
	}
	return meeting.AccessToken{Raw: token, ID: claims.ID, UserID: meeting.UserID(userID), ExpiresAt: claims.ExpiresAt.Time}, nil
}
