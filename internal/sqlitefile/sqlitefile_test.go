package sqlitefile

import (
	"database/sql"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	_ "modernc.org/sqlite"
)

// The URI names the absolute path, whatever URI characters it holds, and
// keeps the query as given.
func TestURI(t *testing.T) {
	wd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	abs := filepath.Join(filepath.VolumeName(wd)+string(filepath.Separator), "x", "y.sqlite") // /x/y.sqlite, or C:\x\y.sqlite
	for _, path := range []string{"a?b/h.sqlite", "a#b/h.sqlite", "a%23b/h.sqlite", "a b/h.sqlite", abs} {
		got, err := URI(path, "mode=ro")
		if err != nil {
			t.Fatal(err)
		}
		u, err := url.Parse(got)
		if err != nil {
			t.Fatal(err)
		}
		uPath := u.Path
		if u.Opaque != "" { // file:C:/... on Windows: no leading slash, so it parses as opaque
			uPath, err = url.PathUnescape(u.Opaque)
		}
		want := path
		if !filepath.IsAbs(path) {
			want = filepath.Join(wd, path)
		}
		if err != nil || u.Scheme != "file" || uPath != filepath.ToSlash(want) || u.RawQuery != "mode=ro" || u.Fragment != "" {
			t.Errorf("%s: %s", path, got)
		}
	}
}

// The driver opens a file by its URI, at a path with URI characters in it.
func TestURIOpens(t *testing.T) {
	name := "a?b#c"
	if runtime.GOOS == "windows" { // where a name can't hold '?'
		name = "a%3Fb#c"
	}
	path := filepath.Join(t.TempDir(), name, "h.sqlite")
	if err := os.Mkdir(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	uri, err := URI(path, "")
	if err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", uri)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec("CREATE TABLE t (x)"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); err != nil {
		t.Errorf("not made at %s: %v", path, err)
	}
}
