package report

import (
	"os"
	"path/filepath"
	"strings"
)

// A run may be opened on another system than it was made on: one from WSL on
// Windows, say. Its results then name files by that system's paths, which are
// never opened here: what such a path would be on this system is another file,
// or one in the working folder.

// elsewhere says whether path is a whole path of another kind of system than
// this one.
func elsewhere(path string) bool {
	return !filepath.IsAbs(path) && (strings.HasPrefix(path, "/") || ofWindows(path))
}

// ofWindows says whether path is a whole path of Windows: from a drive or a host.
func ofWindows(path string) bool {
	if strings.HasPrefix(path, `\\`) {
		return true
	}
	return len(path) > 2 && path[1] == ':' && strings.ContainsRune(`\/`, rune(path[2]))
}

// lastName is the name of the file at path, a whole path of another system. It
// is "" if the name could lead out of a folder on this one.
func lastName(path string) string {
	ends := "/"
	if ofWindows(path) {
		ends = `\/`
	}
	name := path[strings.LastIndexAny(path, ends)+1:]
	if name == "." || name == ".." || strings.ContainsAny(name, `\/:`) {
		return ""
	}
	return name
}

// foundIn is where the file is in dir that had path on another system, or "".
// A link isn't taken: it could lead out of dir.
func foundIn(dir, path string) string {
	name := lastName(path)
	if name == "" {
		return ""
	}
	p := filepath.Join(dir, name)
	if fi, err := os.Lstat(p); err != nil || !fi.Mode().IsRegular() {
		return ""
	}
	return p
}
