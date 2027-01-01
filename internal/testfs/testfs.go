// Package testfs holds what tests need from the file system that Windows
// does differently: no permission bits, and symbolic links only with a
// privilege a coach's account usually lacks.
package testfs

import (
	"os"
	"runtime"
	"testing"
)

// ModeBits is whether files have Unix permission bits. On Windows they
// don't: Go reports 0666 for every writable file and 0777 for every folder,
// and chmod changes only the read-only flag.
const ModeBits = runtime.GOOS != "windows"

// Symlink makes newname a symbolic link to oldname, and fails t if it
// can't; on Windows it skips t instead, since making a link there needs
// Developer Mode or an administrator.
func Symlink(t testing.TB, oldname, newname string) {
	t.Helper()
	if !TrySymlink(t, oldname, newname) {
		t.Skip("can't make a symbolic link here: on Windows it needs Developer Mode or an administrator")
	}
}

// TrySymlink is Symlink for a test that has more to check without the
// link: it says whether the link was made, false only on Windows.
func TrySymlink(t testing.TB, oldname, newname string) bool {
	t.Helper()
	err := os.Symlink(oldname, newname)
	if err != nil && runtime.GOOS == "windows" {
		t.Log("no symbolic link:", err)
		return false
	}
	if err != nil {
		t.Fatal(err)
	}
	return true
}

// NeedModeBits skips t on Windows, which has no Unix permission bits:
// chmod there can't make a file or folder unreadable, or a folder
// read-only.
func NeedModeBits(t testing.TB) {
	t.Helper()
	if !ModeBits {
		t.Skip("Windows has no Unix permission bits")
	}
}

// Unreadable makes the file at path unreadable to this process, and fails
// t if it can't; on Windows it skips t instead, since no mode makes a file
// unreadable to its owner there.
func Unreadable(t testing.TB, path string) {
	t.Helper()
	NeedModeBits(t)
	if err := os.Chmod(path, 0); err != nil {
		t.Fatal(err)
	}
}
