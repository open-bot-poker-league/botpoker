package room

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
)

// Disk is the disk a folder is on.
type Disk struct {
	ID   string // the same for two folders on one disk
	Free uint64 // the bytes this user may still write there
}

// ReadDisk is the disk that dir is on, or will be once it is made: links in it
// are followed. It is an error if the system doesn't say.
func ReadDisk(dir string) (Disk, error) {
	dir, err := filepath.Abs(dir)
	if err != nil {
		return Disk{}, err
	}
	for {
		real, err := filepath.EvalSymlinks(dir)
		if err == nil {
			return readDisk(real)
		}
		up := filepath.Dir(dir)
		if !errors.Is(err, fs.ErrNotExist) || up == dir {
			return Disk{}, err
		}
		if _, err := os.Lstat(dir); err == nil {
			return Disk{}, errors.New(dir + " is a link to nothing")
		}
		dir = up
	}
}
