// Package token is the format of the tokens botpoker signs in with: made
// on the coach's computer, kept there, and known to the server only by
// their sha256. It imports nothing but the standard library, so botpoker
// can use it without linking the server's stores.
package token

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"strings"
)

// Prefix starts every token, so a secret scanner (or a coach) can tell
// one.
const Prefix = "obpl_"

// WebPrefix starts a browser's session token instead: the server makes
// those, and none is ever a botpoker token (Valid refuses it), nor the
// reverse.
const WebPrefix = "obplw_"

// New is a new token: Prefix and 32 random bytes in base64url, unpadded.
func New() (string, error) { return newWith(Prefix) }

// NewWeb is a new browser session token: WebPrefix and 32 random bytes.
func NewWeb() (string, error) { return newWith(WebPrefix) }

func newWith(prefix string) (string, error) {
	var b [32]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return prefix + base64.RawURLEncoding.EncodeToString(b[:]), nil
}

// Valid says whether t has a token's shape (not whether it is anyone's).
func Valid(t string) bool { return validWith(t, Prefix) }

// ValidWeb says whether t has a browser session token's shape.
func ValidWeb(t string) bool { return validWith(t, WebPrefix) }

func validWith(t, prefix string) bool {
	rest, ok := strings.CutPrefix(t, prefix)
	if !ok || len(rest) != 43 {
		return false
	}
	b, err := base64.RawURLEncoding.Strict().DecodeString(rest)
	return err == nil && len(b) == 32
}

// Hash is the sha256 of t: what the server keeps and looks it up by.
func Hash(t string) [32]byte { return sha256.Sum256([]byte(t)) }

// Hex is Hash in lower-case hex, as botpoker sends it.
func Hex(t string) string {
	h := Hash(t)
	return hex.EncodeToString(h[:])
}
