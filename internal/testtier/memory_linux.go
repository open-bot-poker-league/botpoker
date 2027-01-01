package testtier

import (
	"os"
	"syscall"
)

// MemoryTemp, in the commit tier, has the temporary folders of this process
// made in memory, if the computer has a folder there with room to spare: a test
// of small files that are flushed one by one otherwise waits for the disk most
// of its time. It is for packages whose tests keep a few MB at once. A TestMain
// calls it. The push and release tiers use the disk.
func MemoryTemp() {
	const dir, tmpfs, spare = "/dev/shm", 0x01021994, 48 << 20
	var s syscall.Statfs_t
	if !Commit() || syscall.Statfs(dir, &s) != nil || s.Type != tmpfs || s.Bavail*uint64(s.Bsize) < spare {
		return
	}
	made, err := os.MkdirTemp(dir, "obpl-test-") // may this user write there?
	if err != nil {
		return
	}
	os.Remove(made)
	os.Setenv("TMPDIR", dir)
}
