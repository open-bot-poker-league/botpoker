package room

import "golang.org/x/sys/unix"

// blockSize is the size of the blocks that s counts. On Linux that is Frsize,
// where the filesystem gives it: Bsize is then only the best size to read, and
// can be larger.
func blockSize(s *unix.Statfs_t) uint64 {
	if s.Frsize > 0 {
		return uint64(s.Frsize)
	}
	return uint64(s.Bsize)
}
