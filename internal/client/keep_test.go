package client

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/open-bot-poker-league/botpoker/internal/fingerprint"
)

// ownBot is a bot as its coach has it, and its fingerprint.
func ownBot(t *testing.T) (wasm, data string, p fingerprint.Print) {
	t.Helper()
	dir := t.TempDir()
	wasm, data = filepath.Join(dir, "mybot.wasm"), filepath.Join(dir, "mydata")
	os.MkdirAll(filepath.Join(data, "book"), 0o755)
	for name, text := range map[string]string{wasm: "the wasm", filepath.Join(data, "w.bin"): "weights", filepath.Join(data, "book", "r.yaml"): "rules"} {
		if err := os.WriteFile(name, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	p, err := fingerprint.Dir(wasm, data)
	if err != nil {
		t.Fatal(err)
	}
	return wasm, data, p
}

func TestCopyKeepsTheBot(t *testing.T) {
	wasm, data, p := ownBot(t)
	dir := filepath.Join(t.TempDir(), p.Hex)
	bot, err := Copy(context.Background(), p, wasm, data, dir)
	if err != nil || bot != (Bot{p.Hex, filepath.Join(dir, "bot.wasm"), filepath.Join(dir, "data")}) {
		t.Fatalf("%+v, %v", bot, err)
	}
	// The copy stands alone, and is used again.
	os.Remove(wasm)
	os.RemoveAll(data)
	if again, err := Copy(context.Background(), p, wasm, data, dir); err != nil || again != bot {
		t.Fatalf("again: %+v, %v", again, err)
	}
	// A copy that was damaged is not.
	os.WriteFile(filepath.Join(bot.Data, "w.bin"), []byte("damage!"), 0o644)
	if _, err := Copy(context.Background(), p, wasm, data, dir); !errors.Is(err, ErrChanged) {
		t.Fatalf("damaged, and the coach's files gone: %v", err)
	}
	wasm, data, _ = ownBot(t)
	if _, err := Copy(context.Background(), p, wasm, data, dir); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(filepath.Join(bot.Data, "w.bin")); string(got) != "weights" {
		t.Fatalf("w.bin is %q", got)
	}
}

// Two botpokers copy the same bot at once: the later one uses the copy the
// first has kept, and leaves it where it is.
func TestKeepLeavesAnothersCopy(t *testing.T) {
	wasm, _, _ := ownBot(t)
	p, err := fingerprint.Dir(wasm, "")
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(t.TempDir(), p.Hex)
	fill := func(tmp string) error {
		if err := os.Mkdir(filepath.Join(tmp, "data"), 0o755); err != nil {
			return err
		}
		return copyFile(context.Background(), wasm, filepath.Join(tmp, "bot.wasm"), p.WasmBytes)
	}
	var first os.FileInfo
	if _, err := keep(dir, p.Hex, func(tmp string) error {
		if _, err := keep(dir, p.Hex, fill); err != nil {
			return err
		}
		if first, err = os.Stat(dir); err != nil {
			return err
		}
		return fill(tmp)
	}); err != nil {
		t.Fatal(err)
	}
	if now, err := os.Stat(dir); err != nil || !os.SameFile(first, now) {
		t.Fatalf("the first copy was replaced (%v)", err)
	}
}

func TestCopyOfABotWithoutData(t *testing.T) {
	wasm, _, _ := ownBot(t)
	p, err := fingerprint.Dir(wasm, "")
	if err != nil {
		t.Fatal(err)
	}
	if bot, err := Copy(context.Background(), p, wasm, "", filepath.Join(t.TempDir(), p.Hex)); err != nil || bot.Data != "" {
		t.Fatalf("%+v, %v", bot, err)
	}
}

// The files change after they are fingerprinted: the copy is refused, and
// nothing is kept.
func TestCopyOfFilesThatChanged(t *testing.T) {
	for name, change := range map[string]func(wasm, data string) error{
		"wasm rebuilt":   func(wasm, _ string) error { return os.WriteFile(wasm, []byte("THE WASM"), 0o644) },
		"wasm cut short": func(wasm, _ string) error { return os.Truncate(wasm, 3) },
		"wasm removed":   func(wasm, _ string) error { return os.Remove(wasm) },
		"data rewritten": func(_, data string) error {
			return os.WriteFile(filepath.Join(data, "w.bin"), []byte("WEIGHTS"), 0o644)
		},
		"data file gone":   func(_, data string) error { return os.Remove(filepath.Join(data, "book", "r.yaml")) },
		"data folder gone": func(_, data string) error { return os.RemoveAll(data) },
	} {
		wasm, data, p := ownBot(t)
		if err := change(wasm, data); err != nil {
			t.Fatal(err)
		}
		bots := t.TempDir()
		if bot, err := Copy(context.Background(), p, wasm, data, filepath.Join(bots, p.Hex)); !errors.Is(err, ErrChanged) {
			t.Errorf("%s: %+v, %v", name, bot, err)
		}
		if left, _ := os.ReadDir(bots); len(left) != 0 {
			t.Errorf("%s: left %v", name, left)
		}
	}
}

func TestCopyStopsWithItsContext(t *testing.T) {
	wasm, data, p := ownBot(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	bots := t.TempDir()
	_, err := Copy(ctx, p, wasm, data, filepath.Join(bots, p.Hex))
	if left, _ := os.ReadDir(bots); !errors.Is(err, context.Canceled) || len(left) != 0 {
		t.Fatalf("%v, left %v", err, left)
	}
}
