//go:build !unix

package arena

import "io/fs"

// ownerOf can't read a file's owner on this system, so no folder is
// trusted with compiled code and nothing is cached.
func ownerOf(fs.FileInfo) (uid, gid int, ok bool) { return 0, 0, false }
