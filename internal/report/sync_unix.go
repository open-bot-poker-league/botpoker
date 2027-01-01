//go:build unix

package report

import (
	"errors"
	"os"
)

// syncDir makes a change of the names in dir last through a crash.
func syncDir(dir string) error {
	d, err := os.Open(dir)
	if err != nil {
		return err
	}
	return errors.Join(d.Sync(), d.Close())
}
