package sessionid

import (
	"strings"
	"testing"
)

// The id never changes: a session on file is found by it, by a botpoker
// built from other code than the server.
func TestOf(t *testing.T) {
	key := strings.Repeat("0123456789abcdef", 4)
	if got := Of(key, "acc"); got != "352f5fa52b7132d79d0c825ba2f8719d" {
		t.Error(got)
	}
	if Of(key, "acc") == Of(key, "other") || Of(key, "acc") == Of(strings.Repeat("0", 64), "acc") {
		t.Error("two starts have one id")
	}
}
