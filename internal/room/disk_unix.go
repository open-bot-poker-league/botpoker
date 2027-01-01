//go:build linux || darwin

package room

import (
	"errors"
	"fmt"

	"golang.org/x/sys/unix"
)

func readDisk(dir string) (Disk, error) {
	var on unix.Stat_t
	if err := unix.Stat(dir, &on); err != nil {
		return Disk{}, err
	}
	var s unix.Statfs_t
	if err := unix.Statfs(dir, &s); err != nil {
		return Disk{}, err
	}
	if s.Blocks == 0 { // some network and made-up filesystems count nothing
		return Disk{}, errors.New("the system doesn't say how large the disk is")
	}
	return Disk{ID: fmt.Sprint(on.Dev), Free: uint64(s.Bavail) * blockSize(&s)}, nil
}
