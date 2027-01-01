package credentials

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/open-bot-poker-league/botpoker/internal/testfs"
)

func TestNoFileIsEmpty(t *testing.T) {
	f, err := Load(t.TempDir())
	if err != nil || len(f) != 0 {
		t.Fatalf("%v %v", f, err)
	}
}

func TestSaveAndLoadEachServerApart(t *testing.T) {
	home := filepath.Join(t.TempDir(), "home")
	at := time.Date(2026, 12, 20, 8, 15, 0, 0, time.UTC)
	f := File{
		"https://a.test": {Token: "obpl_a", Coach: "Ada"},
		"http://b.test":  {Pending: &Pending{Code: "ABCD-EFGH", Token: "obpl_b", URL: "http://b.test/login?code=ABCD-EFGH", ExpiresAt: at}},
		"http://gone":    {}, // nothing in it: not written
	}
	if err := Save(home, f); err != nil {
		t.Fatal(err)
	}
	fi, err := os.Stat(Path(home))
	if err != nil || testfs.ModeBits && fi.Mode().Perm() != 0o600 {
		t.Fatalf("mode %v %v", fi.Mode(), err)
	}
	if left, _ := filepath.Glob(filepath.Join(home, ".credentials-*")); len(left) != 0 {
		t.Fatalf("left behind: %v", left)
	}
	got, err := Load(home)
	if err != nil || len(got) != 2 || *got["https://a.test"] != (Account{Token: "obpl_a", Coach: "Ada"}) ||
		*got["http://b.test"].Pending != *f["http://b.test"].Pending {
		t.Fatalf("%+v %v", got, err)
	}
	if a := got.For("http://new"); a == nil || got["http://new"] != a {
		t.Fatal("For made no account")
	}
}

// A file others can read is read all the same, and Save replaces it with
// one only its owner can read.
func TestSaveClosesTheFile(t *testing.T) {
	home := t.TempDir()
	os.WriteFile(Path(home), []byte(`{"http://x": {"token": "obpl_old"}}`), 0o644)
	if f, err := Load(home); err != nil || f["http://x"] == nil || f["http://x"].Token != "obpl_old" {
		t.Fatalf("a file others can read: %+v %v", f, err)
	}
	if err := Save(home, File{"http://x": {Token: "obpl_x"}}); err != nil {
		t.Fatal(err)
	}
	if fi, err := os.Stat(Path(home)); err != nil || testfs.ModeBits && fi.Mode().Perm() != 0o600 {
		t.Fatalf("after a save: %v %v", fi.Mode(), err)
	}
}

func TestABadFileIsAnError(t *testing.T) {
	home := t.TempDir()
	os.WriteFile(Path(home), []byte("token: x\n"), 0o600)
	if _, err := Load(home); err == nil || !strings.Contains(err.Error(), Path(home)+" is not a credentials file") {
		t.Fatalf("%v", err)
	}
}

func TestPendingLive(t *testing.T) {
	now := time.Now()
	p := &Pending{ExpiresAt: now.Add(5 * time.Minute)}
	if !p.Live(now) || !p.Live(now.Add(5*time.Minute-time.Nanosecond)) || p.Live(now.Add(5*time.Minute)) || (*Pending)(nil).Live(now) {
		t.Fatal("Live")
	}
}

// The token's variable is left out in any case of letters, which is one name
// on Windows; one whose name only holds it stays.
func TestChildEnv(t *testing.T) {
	t.Setenv(TokenEnv, "secret")
	t.Setenv("Botpoker_Token", "secret")
	t.Setenv(TokenEnv+"_OTHER", "kept")
	got := ChildEnv()
	if !slices.Contains(got, TokenEnv+"_OTHER=kept") {
		t.Error("a variable is missing")
	}
	for _, kv := range got {
		if strings.HasSuffix(kv, "=secret") {
			t.Errorf("the token is there: %s", kv)
		}
	}
	if os.Getenv(TokenEnv) != "secret" {
		t.Error("this process lost its own token")
	}
}
