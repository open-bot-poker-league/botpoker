//go:build unix

package arena

import (
	"io/fs"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"
)

// The folders are read and checked from the root down, and one that
// fails stops the walk: nothing below it is read. A link where a folder
// was is refused.
func TestTheCompileCacheChecksFromTheRootDown(t *testing.T) {
	const me = 1000
	paths := folders(filepath.FromSlash("/a/b/cache"))
	if want := []string{"/", "/a", "/a/b", "/a/b/cache"}; !slices.Equal(paths, want) {
		t.Fatalf("folders %v, want %v", paths, want)
	}
	stat := map[string]fakeInfo{
		"/":          {folder{0, 0, fs.ModeDir | 0o755}},
		"/a":         {folder{0, 2000, fs.ModeDir | 0o775}}, // another group may write
		"/a/b":       {folder{me, me, fs.ModeDir | 0o777}},  // anyone may write
		"/a/b/cache": {folder{me, me, fs.ModeDir | 0o700}},
	}
	var read []string
	lstat := func(p string) (fs.FileInfo, error) {
		read = append(read, p)
		return stat[p], nil
	}
	err := trustedPath(paths, lstat, me)
	if err == nil || !strings.Contains(err.Error(), "the folder above it /a:") || !slices.Equal(read, []string{"/", "/a"}) {
		t.Fatalf("read %v, %v", read, err)
	}
	stat["/a"] = fakeInfo{folder{0, 0, fs.ModeDir | 0o755}}
	stat["/a/b"] = fakeInfo{folder{me, me, fs.ModeSymlink | 0o777}}
	read = nil
	if err := trustedPath(paths, lstat, me); err == nil || !strings.Contains(err.Error(), "/a/b: not a folder") || len(read) != 3 {
		t.Fatalf("a link above it: read %v, %v", read, err)
	}
	stat["/a/b"] = fakeInfo{folder{me, me, fs.ModeDir | 0o755}}
	read = nil
	if err := trustedPath(paths, lstat, me); err != nil || !slices.Equal(read, paths) {
		t.Fatalf("all trusted: read %v, %v", read, err)
	}
}

// fakeInfo is a file info for trustedPath's tests, owned as f says.
type fakeInfo struct{ f folder }

func (i fakeInfo) Name() string       { return "" }
func (i fakeInfo) Size() int64        { return 0 }
func (i fakeInfo) Mode() fs.FileMode  { return i.f.mode }
func (i fakeInfo) ModTime() time.Time { return time.Time{} }
func (i fakeInfo) IsDir() bool        { return i.f.mode.IsDir() }
func (i fakeInfo) Sys() any           { return &syscall.Stat_t{Uid: uint32(i.f.uid), Gid: uint32(i.f.gid)} }
