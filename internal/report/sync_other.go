//go:build !unix

package report

// syncDir does nothing off Unix: Windows can't flush a folder, and NTFS keeps
// changes of names in their order.
func syncDir(string) error { return nil }
