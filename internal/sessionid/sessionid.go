// Package sessionid makes a league session's id from the start that asked
// for it. The server files the session under it, and botpoker works it out
// to ask what became of a start whose answer it never had.
package sessionid

import (
	"crypto/sha256"
	"encoding/hex"
)

// Of is the id of the session that account's start key starts: the same
// start always has the same session, and nobody without the key can work it
// out.
func Of(key, account string) string {
	sum := sha256.Sum256([]byte("league session " + key + " " + account))
	return hex.EncodeToString(sum[:16])
}
