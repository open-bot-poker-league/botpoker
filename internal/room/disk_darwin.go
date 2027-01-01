package room

import "golang.org/x/sys/unix"

// blockSize is the size of the blocks that s counts.
func blockSize(s *unix.Statfs_t) uint64 { return uint64(s.Bsize) }
