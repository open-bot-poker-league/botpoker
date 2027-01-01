package client

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/open-bot-poker-league/botpoker/internal/cachework"
	"github.com/open-bot-poker-league/botpoker/internal/fingerprint"
)

// ErrChanged is wrapped by Copy's error when the files it was copying are
// no longer the ones that were fingerprinted.
var ErrChanged = errors.New("the bot's files changed while they were being copied")

// Copy puts the bot at wasm and data ("" for none), whose fingerprint is
// p, in folder dir as Fetch does a pool bot, and returns where it is. What
// is checked against p is the copy, so a build that replaces the files
// meanwhile either misses the copy or is ErrChanged. Files already in dir
// are used when they still have p's fingerprint. The folder's parent must
// exist, and the caller must hold the home run lock.
func Copy(ctx context.Context, p fingerprint.Print, wasm, data, dir string) (Bot, error) {
	bot, err := keep(dir, p.Hex, func(tmp string) error {
		if err := copyFile(ctx, wasm, filepath.Join(tmp, "bot.wasm"), p.WasmBytes); err != nil {
			return err
		}
		if err := os.Mkdir(filepath.Join(tmp, "data"), 0o755); err != nil {
			return err
		}
		for _, f := range p.Files {
			name := filepath.FromSlash(f.Path)
			to := filepath.Join(tmp, "data", name)
			if err := os.MkdirAll(filepath.Dir(to), 0o755); err != nil {
				return err
			}
			if err := copyFile(ctx, filepath.Join(data, name), to, f.Size); err != nil {
				return err
			}
		}
		return nil
	})
	var other *otherFiles
	if errors.As(err, &other) {
		return Bot{}, fmt.Errorf("%w: %w", ErrChanged, err)
	}
	return bot, err
}

// copyBytes is how much copyFile copies between looks at its context.
const copyBytes = 64 << 20

// copyFile copies the size bytes of from to the new file to.
func copyFile(ctx context.Context, from, to string, size int64) error {
	src, err := os.Open(from)
	if errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("%w: %w", ErrChanged, err)
	}
	if err != nil {
		return err
	}
	defer src.Close()
	dst, err := os.OpenFile(to, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		return err
	}
	defer dst.Close() // for the returns before the Close below
	for left := size; left > 0; {
		if err := ctx.Err(); err != nil {
			return err
		}
		n, err := io.CopyN(dst, src, min(left, copyBytes))
		if err == io.EOF {
			return fmt.Errorf("%w: %s is shorter than it was", ErrChanged, from)
		}
		if err != nil {
			return err
		}
		left -= n
	}
	return dst.Close()
}

// keep makes dir hold the bot with fingerprint fp and returns where its
// files are. Files already there are used when they still have that
// fingerprint. Otherwise fill writes them (bot.wasm and data/) to a new
// folder beside dir, which is moved into place only when they have it: dir
// never holds half a bot.
func keep(dir, fp string, fill func(tmp string) error) (Bot, error) {
	if bot, err := check(dir, fp); err == nil {
		return bot, nil
	}
	tmp, err := cachework.New(filepath.Dir(dir))
	if err != nil {
		return Bot{}, err
	}
	defer os.RemoveAll(tmp) // gone once renamed into place
	if err := fill(tmp); err != nil {
		return Bot{}, err
	}
	if _, err := check(tmp, fp); err != nil {
		return Bot{}, err
	}
	if os.Rename(tmp, dir) == nil {
		return check(dir, fp)
	}
	// Something is there. It stays if another botpoker, which may be
	// playing it by now, has kept the same bot meanwhile.
	if bot, err := check(dir, fp); err == nil {
		return bot, nil
	}
	if err := os.RemoveAll(dir); err != nil { // a copy that no longer checks
		return Bot{}, err
	}
	renamed := os.Rename(tmp, dir)
	bot, err := check(dir, fp)
	if err != nil && renamed != nil {
		return Bot{}, renamed
	}
	return bot, err // the rename may have lost to another botpoker's, of the same files
}

// otherFiles is check's error for a bot that is whole but not the one
// asked for.
type otherFiles struct{ got, want string }

func (e *otherFiles) Error() string {
	return fmt.Sprintf("the files have fingerprint %s, not %s", fingerprint.Short(e.got), fingerprint.Short(e.want))
}

// Kept is the bot fp that is kept in dir, or why it can't be played from there.
func Kept(dir, fp string) (Bot, error) { return check(dir, fp) }

// check is the bot in dir, or why its files don't have fingerprint fp.
func check(dir, fp string) (Bot, error) {
	bot := Bot{Fingerprint: fp, Wasm: filepath.Join(dir, "bot.wasm"), Data: filepath.Join(dir, "data")}
	p, err := fingerprint.Dir(bot.Wasm, bot.Data)
	if err != nil {
		return Bot{}, err
	}
	if p.Hex != fp {
		return Bot{}, &otherFiles{p.Hex, fp}
	}
	if len(p.Files) == 0 {
		bot.Data = ""
	}
	return bot, nil
}
