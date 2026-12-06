package session

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
)

// NewToken returns a fresh opaque credential and the hash under which it is
// stored. The raw value goes to the browser and nowhere else; the store only
// ever sees the hash, so a database read cannot be replayed as a cookie.
//
// 32 random bytes, URL-safe base64 without padding: long enough that
// guessing is not a strategy, and a character set that survives a cookie
// header and a query string unchanged.
func NewToken() (raw, hash string, err error) {
	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		return "", "", err
	}
	raw = base64.RawURLEncoding.EncodeToString(buf)
	return raw, HashToken(raw), nil
}

// HashToken is the one function that turns a presented token into a store
// key. SHA-256 is enough: the input is 256 bits of entropy, so there is
// nothing for a slower hash to protect against.
func HashToken(raw string) string {
	sum := sha256.Sum256([]byte(raw))
	return hex.EncodeToString(sum[:])
}

// Equal compares two tokens in constant time.
func Equal(a, b string) bool {
	return subtle.ConstantTimeCompare([]byte(a), []byte(b)) == 1
}

// NewLinkCode mints a single-use code that links a chat identity to an
// account: 32 random bytes as URL-safe base64 for the wire, and the SHA-256
// of the raw bytes for the store. It is minted in the panel and redeemed in a
// chat, so its format lives here rather than at either end.
func NewLinkCode(random func([]byte) error) (wire string, hash [32]byte, err error) {
	code := make([]byte, 32)
	if err := random(code); err != nil {
		return "", [32]byte{}, err
	}
	return base64.RawURLEncoding.EncodeToString(code), sha256.Sum256(code), nil
}

// LinkCodeHash is the store key for a presented link code, or false when the
// code is not one NewLinkCode could have produced.
func LinkCodeHash(wire string) ([32]byte, bool) {
	code, err := base64.RawURLEncoding.DecodeString(wire)
	if err != nil || len(code) != 32 {
		return [32]byte{}, false
	}
	return sha256.Sum256(code), true
}
