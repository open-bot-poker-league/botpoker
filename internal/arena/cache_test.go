package arena

import (
	"bytes"
	"crypto/sha256"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/open-bot-poker-league/botpoker/internal/limits"
	"github.com/open-bot-poker-league/botpoker/internal/wasmtime"
)

// withCache runs Compile through a cache in a folder of the test's own,
// and puts back the process's cache after.
func withCache(t *testing.T) *diskCache {
	t.Helper()
	was := cache.Load()
	t.Cleanup(func() { cache.Store(was) })
	CacheCompiles(ownDir(t))
	c := cache.Load()
	if c == nil {
		t.Fatal("no cache: see the line above, or this test binary doesn't say which wasmtime it holds")
	}
	return c
}

// ownDir is a folder of the test's own that only this user may use (a
// test's folder follows the umask, which may let the group write), below
// folders a cache trusts; the test is skipped, saying why, where the
// system's temporary folder is not one.
func ownDir(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.Chmod(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := trustedDir(dir); err != nil {
		t.Skipf("the test's temporary folder isn't one a cache would use: %v", err)
	}
	return dir
}

// A module compiled through the cache is kept, taken back the next time
// instead of compiled, and runs as one compiled anew.
func TestTheCompileCacheKeepsAndTakesBack(t *testing.T) {
	c := withCache(t)
	wasm := watModule(t, 2, 0, checkReply, "")
	p, err := Compile(wasm)
	if err != nil {
		t.Fatal(err)
	}
	path := c.path(wasm)
	kept, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("not kept: %v", err)
	}
	old := time.Now().Add(-time.Hour).Truncate(time.Second)
	if err := os.Chtimes(path, old, old); err != nil {
		t.Fatal(err)
	}
	q, err := Compile(wasm)
	if err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if again, _ := os.ReadFile(path); !bytes.Equal(again, kept) || !info.ModTime().After(old) {
		t.Fatalf("taken back: same entry %v, used %v", bytes.Equal(again, kept), info.ModTime())
	}
	for _, p := range []*Program{p, q} {
		if v, fault, err := p.CheckABI(Limits{}, nil); err != nil || fault != nil || v != 2 || p.SHA256() != fmt.Sprintf("%x", sha256.Sum256(wasm)) {
			t.Fatalf("CheckABI: %d %v %v; sha %s", v, fault, err, p.SHA256())
		}
	}
	// A second module is its own entry.
	if _, err := Compile(watModule(t, 2, 0, checkReply, "(global i32 (i32.const 7))")); err != nil {
		t.Fatal(err)
	}
	if n, _ := filepath.Glob(filepath.Join(c.dir, entryPrefix+"*"+entrySuffix)); len(n) != 2 {
		t.Fatalf("entries: %v", n)
	}
}

// An entry wasmtime won't load, its header right but its code made by an
// engine with other settings, or an entry with no header, is compiled
// again and replaced.
func TestTheCompileCacheReplacesWhatWontLoad(t *testing.T) {
	c := withCache(t)
	wasm := watModule(t, 2, 0, checkReply, "")
	other := wasmtime.NewConfig() // no fuel, no epoch: code this engine can't run
	m, err := wasmtime.NewModule(wasmtime.NewEngineWithConfig(other), wasm)
	if err != nil {
		t.Fatal(err)
	}
	foreign, err := m.Serialize()
	if err != nil {
		t.Fatal(err)
	}
	for name, planted := range map[string][]byte{"other settings": c.entry(wasm, foreign), "damaged": []byte("not compiled code")} {
		if err := os.WriteFile(c.path(wasm), planted, 0o600); err != nil {
			t.Fatal(err)
		}
		p, err := Compile(wasm)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if v, fault, err := p.CheckABI(Limits{}, nil); err != nil || fault != nil || v != 2 {
			t.Fatalf("%s: CheckABI: %d %v %v", name, v, fault, err)
		}
		if b, _ := os.ReadFile(c.path(wasm)); bytes.Equal(b, planted) {
			t.Fatalf("%s: not replaced", name)
		}
	}
}

// A module Compile refuses is refused through the cache in the same
// words, and never kept.
func TestTheCompileCacheKeepsNoRefusal(t *testing.T) {
	refused := map[string][]byte{
		"not wasm":        []byte("\x00asm\x01\x00\x00\x00\x01"),
		"other abi":       watModule(t, 99, 0, checkReply, ""),
		"exports nothing": func() []byte { b, _ := wasmtime.Wat2Wasm("(module)"); return b }(),
	}
	want := map[string]string{}
	was := cache.Load()
	cache.Store(nil)
	for name, wasm := range refused {
		if _, err := Compile(wasm); err != nil {
			want[name] = err.Error()
		}
	}
	cache.Store(was)
	if len(want) < 2 {
		t.Fatalf("too few refusals to test: %v", want)
	}
	c := withCache(t)
	for name, wasm := range refused {
		_, err := Compile(wasm)
		if got := ""; err != nil {
			got = err.Error()
			if got != want[name] {
				t.Errorf("%s: %q through the cache, %q without", name, got, want[name])
			}
		} else if want[name] != "" {
			t.Errorf("%s: compiled through the cache, refused without: %s", name, want[name])
		}
		if _, err := os.Stat(c.path(wasm)); want[name] != "" && err == nil {
			t.Errorf("%s: a refused module was kept", name)
		}
	}
}

// An entry for a module past the limits on its shape, as a build with
// looser limits would have kept, is refused as Compile refuses it: the
// cache skips only the compiling, not a check.
func TestTheCompileCacheStillChecksTheShape(t *testing.T) {
	// A bot by its exports, with a function longer than the limit: of all that
	// is over a limit, this compiles quickest.
	wasm := watModule(t, 2, 0, checkReply, "(func"+strings.Repeat(" nop", limits.FunctionBytes)+")")
	_, want := Compile(wasm)
	if want == nil {
		t.Fatal("the module is within the limits")
	}
	c := withCache(t)
	rt, err := shared()
	if err != nil {
		t.Fatal(err)
	}
	m, err := wasmtime.NewModule(rt.engine, wasm)
	if err != nil {
		t.Fatal(err)
	}
	b, err := m.Serialize()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(c.path(wasm), c.entry(wasm, b), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Deserialize(wasm, b); err != nil {
		t.Fatalf("the planted entry doesn't load: %v", err)
	}
	if _, err := Compile(wasm); err == nil || err.Error() != want.Error() {
		t.Fatalf("through the cache: %v; want %v", err, want)
	}
}

// The engine is in the key: a build of another wasmtime, or other
// settings, reads other entries.
func TestTheCompileCacheKeyNamesTheEngine(t *testing.T) {
	wasm := watModule(t, 2, 0, checkReply, "")
	a, b := diskCache{dir: "d", engine: "x"}, diskCache{dir: "d", engine: "y"}
	if a.path(wasm) == b.path(wasm) {
		t.Fatal("the same entry for two engines")
	}
	if id := engineID(); !strings.Contains(id, wasmtime.Path+"@") || !strings.Contains(id, " h1:") {
		t.Fatalf("engine id %q", id)
	}
}

// An entry is taken back only for the module, engine and code its
// header names: one that loads, but names another module, another
// engine, or code other than what follows, is compiled again and
// replaced, and what runs is the module asked for.
func TestTheCompileCacheTakesBackOnlyWhatItsHeaderNames(t *testing.T) {
	c := withCache(t)
	asked := watModule(t, 2, 0, checkReply, "")
	other := watModule(t, 2, 0, "unreachable", "")
	codeOf := func(wasm []byte) []byte {
		t.Helper()
		b, err := CompileSerialized(wasm)
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	askedCode, otherCode := codeOf(asked), codeOf(other)
	sumOf := func(b []byte) []byte { s := sha256.Sum256(b); return s[:] }
	elsewhere := diskCache{dir: c.dir, engine: "another engine"}
	right := c.entry(asked, askedCode)
	// The header's code sum is the 32 bytes just before the code.
	otherCodeUnderAskedSum := append(bytes.Clone(right[:len(right)-len(askedCode)]), otherCode...)
	if !bytes.Equal(otherCodeUnderAskedSum[len(right)-len(askedCode)-sha256.Size:len(right)-len(askedCode)], sumOf(askedCode)) {
		t.Fatal("the planted entry's header isn't laid out as the test thinks")
	}
	for name, planted := range map[string][]byte{
		"another module":     c.entry(other, otherCode),
		"another engine":     elsewhere.entry(asked, askedCode),
		"code not its sum's": otherCodeUnderAskedSum,
	} {
		if err := os.WriteFile(c.path(asked), planted, 0o600); err != nil {
			t.Fatal(err)
		}
		p, err := Compile(asked)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if b, _ := os.ReadFile(c.path(asked)); !bytes.Equal(b, right) {
			t.Fatalf("%s: the entry was not replaced by the module's own", name)
		}
		hostile{hands: 3}.play(t, p) // another's code would trap: a fault
	}
}

// A folder others may write to, or another user's, is not used: nothing
// is cached.
func TestTheCompileCacheUsesOnlyAFolderOfItsOwn(t *testing.T) {
	was := cache.Load()
	t.Cleanup(func() { cache.Store(was) })
	base := ownDir(t)
	open := filepath.Join(base, "open")
	if err := os.Mkdir(open, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(open, 0o777); err != nil {
		t.Fatal(err)
	}
	CacheCompiles(open)
	if cache.Load() != nil {
		t.Fatal("a folder anyone may write to is used")
	}
	mine := filepath.Join(base, "made", "here")
	CacheCompiles(mine)
	info, err := os.Lstat(mine)
	if err != nil || cache.Load() == nil || info.Mode().Perm()&0o077 != 0 {
		t.Fatalf("a folder made here: used %v, %v %v", cache.Load() != nil, info, err)
	}
	f, err := folderOf(info)
	if err != nil {
		t.Fatal(err)
	}
	uid := os.Getuid()
	if err := f.trustedLeaf(uid); err != nil {
		t.Fatal(err)
	}
	if err := f.trustedLeaf(uid + 1); err == nil {
		t.Fatal("another user's folder is trusted")
	}
}

// A folder of its own below one that others may write to is not used:
// they could put a folder of theirs in its place. Reached through a link,
// the folder the link names is the one checked and used.
func TestTheCompileCacheChecksTheFoldersAboveIt(t *testing.T) {
	was := cache.Load()
	t.Cleanup(func() { cache.Store(was) })
	base, err := filepath.EvalSymlinks(ownDir(t)) // as the cache names it: a Mac's temporary folder is behind a link
	if err != nil {
		t.Fatal(err)
	}
	shared := filepath.Join(base, "shared")
	mine := filepath.Join(shared, "mine")
	if err := os.MkdirAll(mine, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(shared, 0o770); err != nil {
		t.Fatal(err)
	}
	if info, err := os.Lstat(shared); err != nil {
		t.Fatal(err)
	} else if f, err := folderOf(info); err != nil || f.gid == 0 {
		t.Skipf("the test's folder has root's group (%v): it would be trusted", err)
	}
	CacheCompiles(mine)
	if cache.Load() != nil {
		t.Fatal("a folder below a group-writable one is used")
	}
	if _, err := trustedDir(mine); err == nil || !strings.Contains(err.Error(), shared) {
		t.Fatalf("the reason names %s: %v", shared, err)
	}
	if err := os.Chmod(shared, 0o755); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(base, "link")
	if err := os.Symlink(mine, link); err != nil {
		t.Fatal(err)
	}
	CacheCompiles(link)
	c := cache.Load()
	if c == nil || c.dir != mine {
		t.Fatalf("through a link: %v", c)
	}
}

// Which folders above the cache's are trusted, by owner, group and mode.
func TestTheFoldersAboveTheCacheThatAreTrusted(t *testing.T) {
	const me, other = 1000, 1001
	for _, c := range []struct {
		what string
		f    folder
		ok   bool
	}{
		{"mine, 755", folder{me, me, fs.ModeDir | 0o755}, true},
		{"root's, 755", folder{0, 0, fs.ModeDir | 0o755}, true},
		{"another user's, 755", folder{other, other, fs.ModeDir | 0o755}, false},
		{"root's, its group root's and group-writable", folder{0, 0, fs.ModeDir | 0o775}, true},
		{"mine, group root's and group-writable", folder{me, 0, fs.ModeDir | 0o775}, true},
		{"root's, another group's and group-writable", folder{0, 2000, fs.ModeDir | 0o775}, false},
		{"root's, another group's and group-writable, setgid", folder{0, 2000, fs.ModeDir | fs.ModeSetgid | 0o775}, false},
		{"root's, group root's but anyone may write", folder{0, 0, fs.ModeDir | 0o777}, false},
		{"root's and sticky, anyone may write (/tmp)", folder{0, 0, fs.ModeDir | fs.ModeSticky | 0o777}, true},
		{"mine and sticky, anyone may write", folder{me, me, fs.ModeDir | fs.ModeSticky | 0o777}, false},
		{"another's and sticky", folder{other, 0, fs.ModeDir | fs.ModeSticky | 0o777}, false},
	} {
		if err := c.f.trustedAbove(me); (err == nil) != c.ok {
			t.Errorf("%s: trusted %v, want %v (%v)", c.what, err == nil, c.ok, err)
		}
	}
}

// CacheCompiles removes its own entries unused for a week and files left
// half-written, keeps the rest of its entries, and touches nothing else
// in the folder, however old.
func TestTheCompileCacheForgetsWhatGoesUnused(t *testing.T) {
	was := cache.Load()
	t.Cleanup(func() { cache.Store(was) })
	dir := ownDir(t)
	key := strings.Repeat("ab", 32)
	stale, fresh := entryPrefix+key+entrySuffix, entryPrefix+strings.Repeat("cd", 32)+entrySuffix
	half := tempPrefix + "123"
	foreign := []string{"notes.txt", key + entrySuffix, entryPrefix + "zz" + entrySuffix, entryPrefix + key + ".txt", "x" + entryPrefix + key + entrySuffix}
	old := time.Now().Add(-cacheKept - time.Hour)
	for _, f := range append([]string{stale, fresh, half}, foreign...) {
		p := filepath.Join(dir, f)
		if err := os.WriteFile(p, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
		if f != fresh {
			if err := os.Chtimes(p, old, old); err != nil {
				t.Fatal(err)
			}
		}
	}
	folder := filepath.Join(dir, entryPrefix+strings.Repeat("ef", 32)+entrySuffix) // a folder with an entry's name
	if err := os.Mkdir(folder, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(folder, old, old); err != nil {
		t.Fatal(err)
	}
	CacheCompiles(dir)
	for _, f := range []string{stale, half} {
		if _, err := os.Stat(filepath.Join(dir, f)); !os.IsNotExist(err) {
			t.Errorf("%s, unused for over a week, is kept: %v", f, err)
		}
	}
	for _, f := range append([]string{fresh, filepath.Base(folder)}, foreign...) {
		if _, err := os.Stat(filepath.Join(dir, f)); err != nil {
			t.Errorf("%s is gone: %v", f, err)
		}
	}
}
