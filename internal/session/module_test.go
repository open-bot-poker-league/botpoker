package session

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/open-bot-poker-league/botpoker/internal/arena"
	"github.com/open-bot-poker-league/botpoker/internal/testfs"
	"github.com/open-bot-poker-league/botpoker/internal/testtier"
)

// Load compiles a bot and lists its data; a missing module or data
// directory is an error.
func TestLoad(t *testing.T) {
	t.Parallel()
	m, err := Load(context.Background(), "Badger", "testdata/guests/tgen", "testdata/guests/tgen/animals/badger")
	if err != nil {
		t.Fatal(err)
	}
	if want, _ := os.ReadFile("testdata/guests/tgen/animals/badger/config.json"); len(want) == 0 {
		t.Fatal("the test's data is missing")
	} else if got, err := fs.ReadFile(m.data, "config.json"); err != nil || string(got) != string(want) {
		t.Fatalf("the module's data: %v", err)
	}
	b, err := m.Start()
	if err != nil || b.Fault() != nil {
		t.Fatalf("%v %v", err, b.Fault())
	}
	b.Close()
	for _, c := range [][2]string{{"", ""}, {"testdata/guests/nothing", ""}, {"nothing.wasm", ""},
		{"testdata/guests/tgen", "testdata/guests/tgen/animals/nothing"}} {
		if _, err := Load(context.Background(), "Badger", c[0], c[1]); err == nil {
			t.Errorf("%q: loaded", c)
		}
	}
}

// A bot loaded from a listing is given the files it lists: one added since
// isn't among them, and is no change.
func TestListingLoadsWhatItLists(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	wasm := filepath.Join(dir, "bot.wasm")
	b, err := arena.Build("testdata/guests/tgen")
	if err != nil {
		t.Fatal(err)
	}
	data := filepath.Join(dir, "data")
	if err := errors.Join(os.WriteFile(wasm, b, 0o644), os.Mkdir(data, 0o755), os.WriteFile(filepath.Join(data, "a"), []byte("1"), 0o644)); err != nil {
		t.Fatal(err)
	}
	l, err := List(wasm, data)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(data, "b"), []byte("2"), 0o644); err != nil {
		t.Fatal(err)
	}
	m, err := l.Load(t.Context(), "Badger")
	if err != nil {
		t.Fatal(err)
	}
	names, err := fs.Glob(m.data, "*")
	if err != nil || len(names) != 1 || names[0] != "a" || l.Changed() != "" {
		t.Errorf("given %q, %v; changed: %q", names, err, l.Changed())
	}
	if err := os.WriteFile(wasm, b[:len(b)-1], 0o644); err != nil {
		t.Fatal(err)
	}
	if got := l.Changed(); got != "its .wasm file has changed" {
		t.Errorf("a new module: %q", got)
	}
	if l, err = List(wasm, ""); err != nil {
		t.Fatal(err)
	}
	if m, err := load(t.Context(), "Badger", "testdata/guests/tgen", func() (fs.FS, error) { return l.data, nil }); err != nil || m.data != nil {
		t.Errorf("with no data folder: %v, %v", m, err)
	}
}

// A bot's data is listed once, and the seat's mount is that list: a link
// to a file is followed when reading, so changing what it points at
// changes what the bot reads; a link to a folder, or a dangling one, is
// refused; the data directory itself may be a link.
func TestDataFiles(t *testing.T) {
	t.Parallel()
	out, dir := t.TempDir(), t.TempDir()
	target := filepath.Join(out, "t.bin")
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(os.WriteFile(target, []byte("a"), 0o644))
	must(os.WriteFile(filepath.Join(dir, "real.bin"), []byte("r"), 0o644))
	must(os.Mkdir(filepath.Join(dir, "sub"), 0o755))
	testfs.Symlink(t, target, filepath.Join(dir, "sub", "link.bin"))
	read := func(d string) string {
		t.Helper()
		f, err := dataFiles(d)
		must(err)
		if len(f) != 2 || f["real.bin"] == "" || f["sub/link.bin"] == "" {
			t.Fatalf("files %v", f)
		}
		r, err := fs.ReadFile(f, "real.bin")
		must(err)
		l, err := fs.ReadFile(f, "sub/link.bin")
		must(err)
		return string(r) + string(l)
	}
	if got := read(dir); got != "ra" {
		t.Fatalf("read %q", got)
	}
	root := filepath.Join(out, "root")
	must(os.Symlink(dir, root))
	if got := read(root); got != "ra" {
		t.Fatalf("through a linked directory, read %q", got)
	}
	must(os.WriteFile(target, []byte("b"), 0o644))
	if got := read(dir); got != "rb" {
		t.Fatalf("a linked file changed, read %q", got)
	}
	for name, link := range map[string]string{"folder": out, "dangling": filepath.Join(out, "none")} {
		bad := t.TempDir()
		must(os.Symlink(link, filepath.Join(bad, "l")))
		if _, err := dataFiles(bad); err == nil {
			t.Errorf("a link to a %s was taken", name)
		}
	}
}

// Bots that share a module compile it once: the animals are one module
// with four data directories. Each still reads its own data.
func TestLoadCompilesEachModuleOnce(t *testing.T) {
	// Not parallel: it swaps the package's compile cache.
	wasm, err := arena.Build("testdata/guests/tgen", testtier.GuestBuildFlags...)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "tgen.wasm")
	if err := os.WriteFile(path, wasm, 0o644); err != nil {
		t.Fatal(err)
	}
	n := 0
	old := compiled
	compiled = &programCache{compile: func(_ context.Context, w []byte) (*arena.Program, error) { n++; return arena.Compile(w) }}
	defer func() { compiled = old }()
	var ms []*Module
	for _, animal := range []string{"badger", "jaguar"} {
		m, err := Load(context.Background(), "A", path, "testdata/guests/tgen/animals/"+animal)
		if err != nil {
			t.Fatal(err)
		}
		ms = append(ms, m)
	}
	b0, _ := fs.ReadFile(ms[0].data, "config.json")
	b1, _ := fs.ReadFile(ms[1].data, "config.json")
	if n != 1 || ms[0].prog != ms[1].prog || len(b0) == 0 || string(b0) == string(b1) {
		t.Fatalf("%d compiles for one module twice; one program %v; data %q %q", n, ms[0].prog == ms[1].prog, b0, b1)
	}
	for _, m := range ms {
		b, err := m.Start()
		if err != nil || b.Fault() != nil {
			t.Fatalf("%v %v", err, b.Fault())
		}
		b.Close()
	}
	// A module that does not compile is not kept: it fails each time.
	bad := filepath.Join(t.TempDir(), "bad.wasm")
	if err := os.WriteFile(bad, []byte("not wasm"), 0o644); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if _, err := Load(context.Background(), "B", bad, ""); err == nil {
			t.Fatal("a module that does not compile loaded")
		}
	}
	if n != 3 {
		t.Fatalf("%d compiles: the bad module should be tried each time", n)
	}
}

// Different modules compile at the same time, and a module asked for
// twice at once compiles once: both asks get its program.
func TestProgramCacheCompilesModulesInParallel(t *testing.T) {
	t.Parallel()
	entered := make(chan string, 4)
	release := make(chan struct{})
	var mu sync.Mutex
	n := map[string]int{}
	c := programCache{compile: func(_ context.Context, w []byte) (*arena.Program, error) {
		mu.Lock()
		n[string(w)]++
		mu.Unlock()
		entered <- string(w)
		<-release
		return &arena.Program{}, nil
	}}
	got := make(chan *arena.Program, 3)
	for _, w := range []string{"a", "b", "a"} {
		go func() {
			p, err := c.get(context.Background(), []byte(w))
			if err != nil {
				t.Error(err)
			}
			got <- p
		}()
	}
	deadline := time.After(10 * time.Second)
	for range 2 { // a and b compile at once: neither waits for the other
		select {
		case <-entered:
		case <-deadline:
			t.Fatal("two different modules did not compile at the same time")
		}
	}
	close(release)
	var ps []*arena.Program
	for range 3 {
		select {
		case p := <-got:
			ps = append(ps, p)
		case <-deadline:
			t.Fatal("an ask never got its program")
		}
	}
	mu.Lock()
	defer mu.Unlock()
	if n["a"] != 1 || n["b"] != 1 {
		t.Fatalf("compiles %v, want each module once", n)
	}
}

// The caller's ctx ends a wait for another ask's compile, and stops a
// compile: one stopped so is not kept, and an ask waiting for it with a
// ctx still live compiles the module again.
func TestProgramCacheStopsWithCtx(t *testing.T) {
	t.Parallel()
	want := &arena.Program{}
	entered := make(chan struct{})
	var calls atomic.Int32
	c := programCache{compile: func(ctx context.Context, w []byte) (*arena.Program, error) {
		if calls.Add(1) == 1 {
			close(entered)
			<-ctx.Done()
			return nil, ctx.Err()
		}
		return want, nil
	}}
	owner, stop := context.WithCancel(context.Background())
	ownerErr := make(chan error, 1)
	go func() { _, err := c.get(owner, []byte("m")); ownerErr <- err }()
	<-entered
	ended, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := c.get(ended, []byte("m")); !errors.Is(err, context.Canceled) {
		t.Fatalf("a wait with its ctx ended: %v", err)
	}
	type answer struct {
		p   *arena.Program
		err error
	}
	waiter := make(chan answer, 1)
	go func() { p, err := c.get(context.Background(), []byte("m")); waiter <- answer{p, err} }()
	time.Sleep(50 * time.Millisecond) // the waiter waits on the stopped compile
	stop()
	if err := <-ownerErr; !errors.Is(err, context.Canceled) {
		t.Fatalf("the stopped compile: %v", err)
	}
	if a := <-waiter; a.p != want || a.err != nil || calls.Load() != 2 {
		t.Fatalf("the live waiter: %v %v after %d compiles", a.p == want, a.err, calls.Load())
	}
}
