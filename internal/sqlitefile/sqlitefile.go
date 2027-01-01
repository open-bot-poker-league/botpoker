// Package sqlitefile names a SQLite database file for the driver, "sqlite".
// It doesn't bring the driver: package sessiondb does, and every program with a
// session.sqlite to open has that one. So what only counts hands (packages
// spots and tally) can be in the server too, without SQLite.
package sqlitefile

import (
	"net/url"
	"path/filepath"
)

// URI is the driver's name for the database file at path, with query
// (as "mode=ro") for its options: a file: URI of the absolute path,
// escaped, so a folder whose name holds '?', '#' or '%' is still that
// folder.
func URI(path, query string) (string, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	u := url.URL{Scheme: "file", OmitHost: true, Path: filepath.ToSlash(abs), RawQuery: query}
	return u.String(), nil
}
