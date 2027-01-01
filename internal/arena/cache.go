package arena

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime/debug"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"github.com/open-bot-poker-league/botpoker/internal/wasmtime"
)

// cacheKept is how long an entry of a compile cache stays unused before
// CacheCompiles removes it.
const cacheKept = 7 * 24 * time.Hour

// The names of a compile cache's files: an entry is entryPrefix, 64 hex
// digits and entrySuffix; a file being written is tempPrefix and more.
// The cache reads and removes no other file of its folder.
const (
	entryPrefix = "obpl-compiled-"
	entrySuffix = ".cwasm"
	tempPrefix  = ".obpl-compiling-"
)

// entryMagic opens every entry, before its header.
const entryMagic = "obpl compiled module 1\n"

// diskCache keeps compiled modules in dir, one file per module, named by
// the module's sha256 and the engine's id.
type diskCache struct{ dir, engine string }

var cache atomic.Pointer[diskCache]

// CacheCompiles is for tests: a test binary's TestMain calls it so that a
// module it compiled in an earlier test process, of any test binary, is
// not compiled again. From then on Compile keeps what it compiles in dir,
// a file per module named by the module's sha256 and the wasmtime build
// and settings that compiled it, and takes a module back from there
// instead of compiling it.
//
// An entry is taken back only if its header names the same module (its
// sha256), the same engine, and the sha256 of the compiled code that
// follows; and then the module is checked as Compile checks any module
// (CheckShape, then its imports and exports). Only the compiling is
// skipped, and the code is what CompileSerialized made of those same
// bytes with this wasmtime. An entry that fails any of that, or that
// wasmtime won't load, is compiled again and replaced; a module that
// doesn't compile is never kept.
//
// dir is made if missing, readable by this user only, and used only if it
// is a folder owned by this user that no one else may write to, below
// folders no one else could replace it in (see trustedDir); else nothing
// is cached and one line on standard error says why. Entries
// unused for a week, and files left half-written, are removed here; no
// other file in dir is touched. With dir "", or if this binary doesn't
// say which wasmtime it holds, nothing is cached.
//
// Never call it in a program that runs bots it didn't build: the files
// are machine code that wasmtime runs as it finds them.
func CacheCompiles(dir string) {
	cache.Store(nil)
	engine := engineID()
	if dir == "" || engine == "" {
		return
	}
	dir, err := trustedDir(dir)
	if err != nil {
		fmt.Fprintf(os.Stderr, "arena: not caching compiles in %s: %v\n", dir, err)
		return
	}
	if entries, err := os.ReadDir(dir); err == nil {
		for _, e := range entries {
			if !e.Type().IsRegular() || !cacheFile(e.Name()) {
				continue
			}
			if info, err := e.Info(); err == nil && time.Since(info.ModTime()) > cacheKept {
				os.Remove(filepath.Join(dir, e.Name()))
			}
		}
	}
	cache.Store(&diskCache{dir: dir, engine: engine})
}

// trustedDir makes dir if it is missing, and is dir with its links
// resolved, the path to use from then on, if no one but this user (and
// root) can change what that path holds:
//
//   - dir itself is a folder this user owns that neither group nor others
//     may write to;
//   - each folder above it is owned by this user or root, and neither group
//     nor others may write to it, except: a folder whose group is root's
//     (gid 0), which only root's group may write to, and root can change
//     anything anyway; and a sticky folder root owns (/tmp), in which only
//     the owner of an entry may rename or remove it.
//
// Anyone else who could write to a folder above it could rename dir away
// and put a folder of their own in its place, after the check. The
// folders are checked from the root down (see trustedPath).
func trustedDir(dir string) (string, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return dir, err
	}
	abs, err := filepath.Abs(dir)
	if err != nil {
		return dir, err
	}
	resolved, err := filepath.EvalSymlinks(abs)
	if err != nil {
		return dir, err
	}
	if err := trustedPath(folders(resolved), os.Lstat, os.Getuid()); err != nil {
		return dir, err
	}
	return resolved, nil
}

// folders is p's folders from the root down to p itself.
func folders(p string) []string {
	var up []string
	for {
		up = append(up, p)
		parent := filepath.Dir(p)
		if parent == p {
			break
		}
		p = parent
	}
	slices.Reverse(up)
	return up
}

// trustedPath is nil if the folders from the root down to the cache's own
// folder, the last of paths, are as trustedDir says, each read with lstat
// (a link is not a folder). They are read and checked from the root down,
// so a folder is read only once every folder above it has been found to
// let no one else replace it; the cache's own folder comes last.
func trustedPath(paths []string, lstat func(string) (fs.FileInfo, error), uid int) error {
	for k, p := range paths {
		leaf := k == len(paths)-1
		info, err := lstat(p)
		if err != nil {
			return err
		}
		f, err := folderOf(info)
		if err == nil {
			if leaf {
				err = f.trustedLeaf(uid)
			} else {
				err = f.trustedAbove(uid)
			}
		}
		if err != nil {
			if leaf {
				return err
			}
			return fmt.Errorf("the folder above it %s: %v", p, err)
		}
	}
	return nil
}

// folder is what trustedDir reads of a folder: its owner, its group and
// its mode.
type folder struct {
	uid, gid int
	mode     fs.FileMode
}

// folderOf is info's folder, or why it can't be one trustedDir takes.
func folderOf(info fs.FileInfo) (folder, error) {
	if !info.IsDir() {
		return folder{}, errors.New("not a folder")
	}
	uid, gid, ok := ownerOf(info)
	if !ok {
		return folder{}, errors.New("its owner can't be read here")
	}
	return folder{uid: uid, gid: gid, mode: info.Mode()}, nil
}

// trustedLeaf is nil if f is a folder uid owns that no one else may write
// to: the cache's own folder.
func (f folder) trustedLeaf(uid int) error {
	if f.mode.Perm()&0o022 != 0 {
		return fmt.Errorf("others may write to it (%s)", f.mode.Perm())
	}
	if f.uid != uid {
		return fmt.Errorf("owned by user %d, not this user (%d)", f.uid, uid)
	}
	return nil
}

// trustedAbove is nil if f, a folder above the cache's, lets no one but
// uid and root replace what it holds (see trustedDir).
func (f folder) trustedAbove(uid int) error {
	if f.uid != uid && f.uid != 0 {
		return fmt.Errorf("owned by user %d, not this user (%d) or root", f.uid, uid)
	}
	w := f.mode.Perm() & 0o022
	switch {
	case w == 0:
		return nil
	case f.mode&fs.ModeSticky != 0 && f.uid == 0:
		return nil
	case w == 0o020 && f.gid == 0:
		return nil
	case f.mode&fs.ModeSticky != 0:
		return fmt.Errorf("others may write to it (%s), and it is sticky but not root's", f.mode.Perm())
	default:
		return fmt.Errorf("others may write to it (%s, group %d)", f.mode.Perm(), f.gid)
	}
}

// cacheFile is whether name is one of a compile cache's files.
func cacheFile(name string) bool {
	if strings.HasPrefix(name, tempPrefix) {
		return true
	}
	hexKey, hasPrefix := strings.CutPrefix(name, entryPrefix)
	hexKey, hasSuffix := strings.CutSuffix(hexKey, entrySuffix)
	if !hasPrefix || !hasSuffix || len(hexKey) != 64 {
		return false
	}
	_, err := hex.DecodeString(hexKey)
	return err == nil
}

// engineID names the compiler of this build: the wasmtime module's
// version and checksum (the checksum covers the native library it
// carries) and the engine's settings. "" if the build doesn't say.
func engineID() string {
	info, ok := debug.ReadBuildInfo()
	if !ok {
		return ""
	}
	for _, d := range info.Deps {
		if d.Path != wasmtime.Path {
			continue
		}
		if d.Replace != nil {
			d = d.Replace
		}
		if d.Sum == "" {
			return "" // a local replacement: nothing names its contents
		}
		return d.Path + "@" + d.Version + " " + d.Sum + " " + strings.Join(engineSettings, ",")
	}
	return ""
}

// compile is Compile through the cache.
func (c *diskCache) compile(wasm []byte) (*Program, error) {
	if err := CheckShape(wasm); err != nil {
		return nil, err
	}
	path := c.path(wasm)
	if b, err := os.ReadFile(path); err == nil {
		if code, ok := c.code(wasm, b); ok {
			if p, err := Deserialize(wasm, code); err == nil {
				now := time.Now()
				os.Chtimes(path, now, now) // used: kept another week
				return p, nil
			}
		}
	}
	code, err := CompileSerialized(wasm)
	if err != nil {
		return nil, err
	}
	keep(path, c.entry(wasm, code))
	return Deserialize(wasm, code)
}

// path is the file of wasm's entry.
func (c *diskCache) path(wasm []byte) string {
	key := sha256.Sum256([]byte(c.engine + "\x00" + string(wasm)))
	return filepath.Join(c.dir, entryPrefix+hex.EncodeToString(key[:])+entrySuffix)
}

// entry is what the cache keeps for wasm compiled to code: entryMagic,
// then a header of the module's sha256, the engine's id (its length in
// two bytes, then the id) and code's sha256, then code.
func (c *diskCache) entry(wasm, code []byte) []byte {
	mod, sum := sha256.Sum256(wasm), sha256.Sum256(code)
	var b bytes.Buffer
	b.WriteString(entryMagic)
	b.Write(mod[:])
	binary.Write(&b, binary.BigEndian, uint16(len(c.engine)))
	b.WriteString(c.engine)
	b.Write(sum[:])
	b.Write(code)
	return b.Bytes()
}

// code is the compiled code in entry b, if b is an entry of wasm by this
// engine whose code is the code its header names.
func (c *diskCache) code(wasm, b []byte) ([]byte, bool) {
	rest, ok := bytes.CutPrefix(b, []byte(entryMagic))
	if !ok || len(rest) < sha256.Size+2 {
		return nil, false
	}
	if mod := sha256.Sum256(wasm); !bytes.Equal(rest[:sha256.Size], mod[:]) {
		return nil, false
	}
	rest = rest[sha256.Size:]
	n := int(binary.BigEndian.Uint16(rest))
	rest = rest[2:]
	if len(rest) < n+sha256.Size || string(rest[:n]) != c.engine {
		return nil, false
	}
	rest = rest[n:]
	sum, code := rest[:sha256.Size], rest[sha256.Size:]
	if got := sha256.Sum256(code); !bytes.Equal(sum, got[:]) {
		return nil, false
	}
	return code, true
}

// keep writes b to path whole or not at all, for test processes that
// read and write the same entries at once. A failure only loses the entry.
func keep(path string, b []byte) {
	f, err := os.CreateTemp(filepath.Dir(path), tempPrefix+"*")
	if err != nil {
		return
	}
	_, werr := f.Write(b)
	if cerr := f.Close(); werr != nil || cerr != nil || os.Rename(f.Name(), path) != nil {
		os.Remove(f.Name())
	}
}
