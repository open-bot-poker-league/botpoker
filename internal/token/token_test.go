package token

import (
	"crypto/sha256"
	"encoding/hex"
	"strings"
	"testing"
)

func TestNew(t *testing.T) {
	a, err := New()
	if err != nil {
		t.Fatal(err)
	}
	b, _ := New()
	if !Valid(a) || !Valid(b) || a == b || len(a) != len(Prefix)+43 {
		t.Fatalf("tokens %q and %q", a, b)
	}
	sum := sha256.Sum256([]byte(a))
	if Hash(a) != sum || Hex(a) != hex.EncodeToString(sum[:]) {
		t.Fatal("hash")
	}
}

func TestValid(t *testing.T) {
	good, _ := New()
	rest := strings.TrimPrefix(good, Prefix)
	for _, bad := range []string{
		"", rest, "obpl-" + rest, Prefix + rest[:42], Prefix + rest + "A",
		Prefix + rest[:42] + "=", Prefix + rest[:42] + "+", Prefix + rest[:42] + " ",
		// The last character carries 2 spare bits, which must be 0: B's are 01.
		Prefix + rest[:42] + "B",
	} {
		if Valid(bad) {
			t.Errorf("Valid(%q)", bad)
		}
	}
}

// A browser's session token and a botpoker token are never each other.
func TestWebIsNotBearer(t *testing.T) {
	web, err := NewWeb()
	if err != nil {
		t.Fatal(err)
	}
	cli, _ := New()
	if !ValidWeb(web) || len(web) != len(WebPrefix)+43 || !strings.HasPrefix(web, WebPrefix) {
		t.Fatalf("web token %q", web)
	}
	if Valid(web) || ValidWeb(cli) {
		t.Fatalf("Valid(%q) = %v, ValidWeb(%q) = %v", web, Valid(web), cli, ValidWeb(cli))
	}
	rest := strings.TrimPrefix(web, WebPrefix)
	for _, bad := range []string{rest, Prefix + "w" + rest[:42], WebPrefix + rest[:42], WebPrefix + rest[:42] + "B"} {
		if ValidWeb(bad) {
			t.Errorf("ValidWeb(%q)", bad)
		}
	}
}
