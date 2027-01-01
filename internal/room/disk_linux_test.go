package room

import (
	"os"
	"path/filepath"
	"testing"

	"golang.org/x/sys/unix"
)

func TestReadDiskFollowsLinks(t *testing.T) {
	const other = "/dev/shm"
	dir := t.TempDir()
	here, err := ReadDisk(dir)
	if err != nil {
		t.Fatal(err)
	}
	there, err := ReadDisk(other)
	if err != nil || there.ID == here.ID {
		t.Skipf("no second disk to try: %v", err)
	}
	if err := os.Symlink(other, filepath.Join(dir, "bots")); err != nil {
		t.Fatal(err)
	}
	if got, err := ReadDisk(filepath.Join(dir, "bots", "new")); err != nil || got.ID != there.ID {
		t.Errorf("%+v, %v, want %+v", got, err, there)
	}
}

func TestBlockSize(t *testing.T) {
	for _, c := range []struct {
		s    unix.Statfs_t
		want uint64
	}{
		{unix.Statfs_t{Bsize: 1 << 20, Frsize: 4096}, 4096},
		{unix.Statfs_t{Bsize: 4096}, 4096},
	} {
		if got := blockSize(&c.s); got != c.want {
			t.Errorf("Bsize %d, Frsize %d: %d, want %d", c.s.Bsize, c.s.Frsize, got, c.want)
		}
	}
}
