package room

import (
	"os"
	"path/filepath"
	"testing"
)

// A folder that isn't there yet is on the disk it will be made on, and a link
// is on the disk it leads to.
func TestReadDisk(t *testing.T) {
	dir := t.TempDir()
	want, err := ReadDisk(dir)
	if err != nil || want.ID == "" || want.Free == 0 {
		t.Fatalf("%+v, %v", want, err)
	}
	if got, err := ReadDisk(filepath.Join(dir, "not", "there")); err != nil || got.ID != want.ID {
		t.Errorf("not made yet: %+v, %v, want %+v", got, err, want)
	}
	if err := os.Symlink(filepath.Join(dir, "nothing"), filepath.Join(dir, "link")); err != nil {
		t.Skip(err)
	}
	if got, err := ReadDisk(filepath.Join(dir, "link", "in")); err == nil {
		t.Errorf("a link to nothing: %+v", got)
	}
}
