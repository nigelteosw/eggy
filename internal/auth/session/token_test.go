package session

import (
	"strings"
	"testing"
)

func TestNewTokenIsRandomURLSafeAndHashesDeterministically(t *testing.T) {
	raw1, hash1, err := NewToken()
	if err != nil {
		t.Fatal(err)
	}
	raw2, hash2, err := NewToken()
	if err != nil {
		t.Fatal(err)
	}
	if raw1 == raw2 || hash1 == hash2 {
		t.Fatal("two tokens collided")
	}
	if len(raw1) != 43 || strings.ContainsAny(raw1, "+/=") {
		t.Fatalf("raw token %q is not 32 bytes of URL-safe base64", raw1)
	}
	if HashToken(raw1) != hash1 || len(hash1) != 64 {
		t.Fatalf("hash %q does not match the token", hash1)
	}
	if strings.Contains(hash1, raw1) {
		t.Fatal("the hash contains the raw token")
	}
}

// A link code is minted by the panel and redeemed by a chat connection; the
// two ends agree on its format only through these two functions.
func TestLinkCodeRoundTrips(t *testing.T) {
	wire, hash, err := NewLinkCode(func(b []byte) error {
		for i := range b {
			b[i] = byte(i)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(wire) != 43 || strings.ContainsAny(wire, "+/=") {
		t.Fatalf("wire %q is not 32 bytes of URL-safe base64", wire)
	}
	parsed, ok := LinkCodeHash(wire)
	if !ok || parsed != hash {
		t.Fatalf("parsed=%x ok=%v, want %x", parsed, ok, hash)
	}
}

func TestLinkCodeHashRefusesMalformedCodes(t *testing.T) {
	for _, wire := range []string{"", "not base64!", "c2hvcnQ", strings.Repeat("A", 44)} {
		if _, ok := LinkCodeHash(wire); ok {
			t.Errorf("accepted %q", wire)
		}
	}
}
