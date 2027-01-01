package fingerprint

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"testing/iotest"

	"github.com/open-bot-poker-league/botpoker/internal/limits"
	"github.com/open-bot-poker-league/botpoker/internal/testfs"
)

func sum(b []byte) string { s := sha256.Sum256(b); return hex.EncodeToString(s[:]) }

// write makes a bot: wasm bytes and data files (path -> content) under a temp dir.
func write(t *testing.T, wasm []byte, data map[string]string) (string, string) {
	t.Helper()
	dir := t.TempDir()
	w := filepath.Join(dir, "bot.wasm")
	if err := os.WriteFile(w, wasm, 0o644); err != nil {
		t.Fatal(err)
	}
	d := filepath.Join(dir, "data")
	if err := os.Mkdir(d, 0o755); err != nil {
		t.Fatal(err)
	}
	for p, c := range data {
		full := filepath.Join(d, filepath.FromSlash(p))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(c), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return w, d
}

func tarOf(t *testing.T, entries ...tar.Header) []byte {
	t.Helper()
	var b bytes.Buffer
	tw := tar.NewWriter(&b)
	for _, h := range entries {
		body := h.Linkname // the test carries a regular file's content here
		if h.Typeflag == tar.TypeReg {
			h.Size, h.Linkname = int64(len(body)), ""
		}
		if err := tw.WriteHeader(&h); err != nil {
			t.Fatal(err)
		}
		if h.Typeflag == tar.TypeReg {
			tw.Write([]byte(body))
		}
	}
	tw.Close()
	return b.Bytes()
}

// The scheme as the contract writes it, spelled out by hand: a change to
// what is hashed fails here.
func TestTheSchemeAsWritten(t *testing.T) {
	wasm := []byte("\x00asm\x01\x00\x00\x00")
	w, d := write(t, wasm, map[string]string{"b.bin": "bee", "a/x.txt": "hello"})
	got, err := Dir(w, d)
	if err != nil {
		t.Fatal(err)
	}
	canon := "obpl-fp-v1\n" + sum(wasm) + "\n" +
		"a/x.txt\t5\t" + sum([]byte("hello")) + "\n" +
		"b.bin\t3\t" + sum([]byte("bee")) + "\n"
	if want := sum([]byte(canon)); got.Hex != want {
		t.Fatalf("fingerprint %s, want %s", got.Hex, want)
	}
	if got.WasmBytes != int64(len(wasm)) || got.DataBytes != 8 || len(got.Files) != 2 || got.Files[0].Path != "a/x.txt" {
		t.Fatalf("print %+v", got)
	}
	if got.Short() != got.Hex[:12] || len(got.Short()) != 12 || !Valid(got.Hex) {
		t.Fatalf("short %q of %q", got.Short(), got.Hex)
	}
}

// A known fingerprint, so a change of scheme can't pass by changing both
// the code and the hand-written spelling above.
func TestAKnownFingerprint(t *testing.T) {
	got, err := Sum(sum([]byte("wasm")), []File{{Path: "w.bin", Size: 7, SHA256: sum([]byte("weights"))}})
	if err != nil {
		t.Fatal(err)
	}
	if want := "8b711b1268783fa1ba1196740c944240122b80f2ddca4c05d77ef5df876f4b0c"; got != want {
		t.Fatalf("fingerprint %s, want %s", got, want)
	}
}

func TestNoDataIsAnEmptyFolder(t *testing.T) {
	w, d := write(t, []byte("wasm"), nil)
	a, err := Dir(w, "")
	if err != nil {
		t.Fatal(err)
	}
	b, err := Dir(w, d)
	if err != nil {
		t.Fatal(err)
	}
	c, err := Tar(sum([]byte("wasm")), 4, bytes.NewReader(tarOf(t)))
	if err != nil {
		t.Fatal(err)
	}
	if a.Hex != b.Hex || a.Hex != c.Hex {
		t.Fatalf("no data %s, empty folder %s, empty tar %s", a.Hex, b.Hex, c.Hex)
	}
}

// What the CLI computes from a folder, the server computes from the same
// files in a tar, in any order, with or without "./" and an entry for the folder itself.
func TestDirAndTarAgree(t *testing.T) {
	wasm := []byte("module")
	w, d := write(t, wasm, map[string]string{"z": "1", "a/b/c.bin": "22", "a/d": ""})
	fromDir, err := Dir(w, d)
	if err != nil {
		t.Fatal(err)
	}
	tb := tarOf(t,
		tar.Header{Name: "./", Typeflag: tar.TypeDir, Mode: 0o755},
		tar.Header{Name: "./z", Typeflag: tar.TypeReg, Linkname: "1", Mode: 0o644},
		tar.Header{Name: "a/d", Typeflag: tar.TypeReg, Linkname: "", Mode: 0o644},
		tar.Header{Name: "a/b/c.bin", Typeflag: tar.TypeReg, Linkname: "22", Mode: 0o644})
	fromTar, err := Tar(sum(wasm), int64(len(wasm)), bytes.NewReader(tb))
	if err != nil {
		t.Fatal(err)
	}
	if fromDir.Hex != fromTar.Hex || fromTar.DataBytes != 3 || len(fromTar.Files) != 3 {
		t.Fatalf("dir %+v\ntar %+v", fromDir, fromTar)
	}
}

// An upload's data can arrive before its wasm: its files first, the
// fingerprint once the wasm is known, the same as Tar's.
func TestTarFilesThenFilesIsTar(t *testing.T) {
	wasm := []byte("module")
	tb := tarOf(t,
		tar.Header{Name: "b", Typeflag: tar.TypeReg, Linkname: "22", Mode: 0o644},
		tar.Header{Name: "a", Typeflag: tar.TypeReg, Linkname: "1", Mode: 0o644})
	files, err := TarFiles(bytes.NewReader(tb))
	if err != nil {
		t.Fatal(err)
	}
	later, err := Files(sum(wasm), int64(len(wasm)), files)
	if err != nil {
		t.Fatal(err)
	}
	whole, err := Tar(sum(wasm), int64(len(wasm)), bytes.NewReader(tb))
	if err != nil || later.Hex != whole.Hex || later.DataBytes != 3 {
		t.Fatalf("TarFiles then Files %+v\nTar %+v %v", later, whole, err)
	}
	if files[0].Path != "b" {
		t.Fatalf("Files sorted the caller's slice: %+v", files)
	}
	if _, err := Files(sum(wasm), limits.WasmBytes+1, files); !errors.Is(err, ErrTooBig) {
		t.Fatalf("Files with a wasm over its limit: %v", err)
	}
}

func TestEachByteCounts(t *testing.T) {
	base, err := Sum(sum([]byte("w")), []File{{"a", 1, sum([]byte("x"))}})
	if err != nil {
		t.Fatal(err)
	}
	for name, files := range map[string][]File{
		"renamed": {{"b", 1, sum([]byte("x"))}},
		"resized": {{"a", 2, sum([]byte("x"))}},
		"changed": {{"a", 1, sum([]byte("y"))}},
		"added":   {{"a", 1, sum([]byte("x"))}, {"b", 0, sum(nil)}},
		"none":    nil,
	} {
		got, err := Sum(sum([]byte("w")), files)
		if err != nil {
			t.Fatal(name, err)
		}
		if got == base {
			t.Errorf("%s: same fingerprint", name)
		}
	}
	two := []File{{"b", 2, sum([]byte("yy"))}, {"a", 1, sum([]byte("x"))}}
	turned, _ := Sum(sum([]byte("w")), two)
	ordered, _ := Sum(sum([]byte("w")), []File{two[1], two[0]})
	if turned != ordered {
		t.Error("the files' order changed the fingerprint")
	}
	if two[0].Path != "b" {
		t.Error("Sum reordered its caller's slice")
	}
	other, _ := Sum(sum([]byte("v")), []File{{"a", 1, sum([]byte("x"))}})
	if other == base {
		t.Error("another wasm: same fingerprint")
	}
}

func TestBadInputsAreRefused(t *testing.T) {
	good := sum([]byte("x"))
	for name, c := range map[string]struct {
		wasm  string
		files []File
		says  string
	}{
		"wasm not hex":   {"XYZ", nil, "64 lowercase hex"},
		"wasm uppercase": {strings.ToUpper(good), nil, "64 lowercase hex"},
		"twice":          {good, []File{{"a", 1, good}, {"a", 1, good}}, "appears twice"},
		"tab":            {good, []File{{"a\tb", 1, good}}, `holds '\t'`},
		"newline":        {good, []File{{"a\nb", 1, good}}, `holds '\n'`},
		"absolute":       {good, []File{{"/a", 1, good}}, "absolute"},
		"dotdot":         {good, []File{{"../a", 1, good}}, "leaves the data folder"},
		"unclean":        {good, []File{{"a//b", 1, good}}, "not clean"},
		"dot part":       {good, []File{{"a/./b", 1, good}}, "not clean"},
		"backslash":      {good, []File{{`a\b`, 1, good}}, `holds a \,`},
		"empty":          {good, []File{{"", 1, good}}, "empty"},
		"negative":       {good, []File{{"a", -1, good}}, "size -1"},
		"long path":      {good, []File{{strings.Repeat("p", limits.PathBytes+1), 1, good}}, "over the limit of 200"},
		"file sha":       {good, []File{{"a", 1, "nope"}}, "64 lowercase hex"},
	} {
		if _, err := Sum(c.wasm, c.files); err == nil || !strings.Contains(err.Error(), c.says) {
			t.Errorf("%s: %v, want an error saying %q", name, err, c.says)
		}
	}
}

func TestASymlinkIsRefused(t *testing.T) {
	w, d := write(t, []byte("w"), map[string]string{"real": "x"})
	if _, err := Dir(w, filepath.Join(d, "real")); err == nil || !strings.Contains(err.Error(), "not a folder") {
		t.Fatalf("data a file: %v", err)
	}
	if _, err := Dir(filepath.Join(d, "nothing.wasm"), ""); err == nil {
		t.Fatal("missing wasm: no error")
	}
	testfs.Symlink(t, filepath.Join(d, "real"), filepath.Join(d, "link"))
	if _, err := Dir(w, d); err == nil || !strings.Contains(err.Error(), "not a regular file") {
		t.Fatalf("symlink in data: %v", err)
	}
}

func TestTarRefuses(t *testing.T) {
	wasm := sum([]byte("w"))
	for name, h := range map[string]tar.Header{
		"symlink":  {Name: "l", Typeflag: tar.TypeSymlink, Linkname: "/etc/passwd"},
		"hardlink": {Name: "l", Typeflag: tar.TypeLink, Linkname: "a"},
		"escape":   {Name: "../evil", Typeflag: tar.TypeReg, Linkname: "x"},
		"absolute": {Name: "/evil", Typeflag: tar.TypeReg, Linkname: "x"},
		"dir dots": {Name: "a/../../", Typeflag: tar.TypeDir},
		"folder":   {Name: "a/", Typeflag: tar.TypeDir},
		"empty":    {Name: "./a/b", Typeflag: tar.TypeDir},
	} {
		if _, err := Tar(wasm, 1, bytes.NewReader(tarOf(t, h))); err == nil {
			t.Errorf("%s: taken", name)
		}
	}
	if _, err := TarFiles(bytes.NewReader(tarOf(t, tar.Header{Name: "a/", Typeflag: tar.TypeDir}))); err == nil || err.Error() != `data.tar: "a/" is a folder: send files only` {
		t.Errorf("a folder: %v", err)
	}
	long := tar.Header{Name: strings.Repeat("a/", 1<<16), Typeflag: tar.TypeDir}
	if _, err := TarFiles(bytes.NewReader(tarOf(t, long))); err == nil || len(err.Error()) > 2*limits.PathBytes {
		t.Errorf("a folder with a long name: an error of %d bytes", len(fmt.Sprint(err)))
	}
	twice := tarOf(t, tar.Header{Name: "a", Typeflag: tar.TypeReg, Linkname: "1"}, tar.Header{Name: "./a", Typeflag: tar.TypeReg, Linkname: "2"})
	if _, err := Tar(wasm, 1, bytes.NewReader(twice)); err == nil || !strings.Contains(err.Error(), "twice") {
		t.Errorf("a path twice: %v", err)
	}
	if _, err := Tar(wasm, 1, strings.NewReader("not a tar at all, long enough to be read as a header block")); err == nil {
		t.Error("garbage: taken")
	}
}

func TestValidAndShort(t *testing.T) {
	h := sum([]byte("x"))
	for s, want := range map[string]bool{h: true, strings.ToUpper(h): false, h[:63]: false, h + "0": false, "": false, strings.Repeat("g", 64): false} {
		if Valid(s) != want {
			t.Errorf("Valid(%q) = %v", s, !want)
		}
	}
	if Short("abc") != "abc" || Short(h) != h[:12] {
		t.Error("Short")
	}
}

// The limits, at their edges: at a limit is taken, one past it is not.
func TestLimits(t *testing.T) {
	good := sum([]byte("x"))
	many := func(n int, size int64) []File {
		fs := make([]File, n)
		for i := range fs {
			fs[i] = File{Path: fmt.Sprintf("f%04d", i), Size: size, SHA256: good}
		}
		return fs
	}
	for name, c := range map[string]struct {
		files []File
		want  error
	}{
		"files at the limit": {many(limits.DataFiles, 0), nil},
		"one file too many":  {many(limits.DataFiles+1, 0), ErrTooMany},
		"bytes at the limit": {[]File{{"a", limits.DataBytes, good}}, nil},
		"one byte too many":  {[]File{{"a", limits.DataBytes - 1, good}, {"b", 2, good}}, ErrTooBig},
		"path at the limit":  {[]File{{strings.Repeat("p", limits.PathBytes), 1, good}}, nil},
	} {
		_, err := Sum(good, c.files)
		if c.want == nil && err != nil || c.want != nil && !errors.Is(err, c.want) {
			t.Errorf("%s: %v, want %v", name, err, c.want)
		}
	}
}

// Dir and Tar stop at the first file past a limit, before reading it: an
// unreadable sparse file of more than the limit is refused, not read.
func TestDirAndTarStopAtALimit(t *testing.T) {
	w, d := write(t, []byte("w"), nil)
	big := filepath.Join(d, "big")
	if err := os.WriteFile(big, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Truncate(big, limits.DataBytes+1); err != nil {
		t.Fatal(err)
	}
	os.Chmod(big, 0) // unreadable: reading it fails, so only a refusal before reading passes
	if _, err := Dir(w, d); !errors.Is(err, ErrTooBig) {
		t.Fatalf("data past the limit: %v", err)
	}
	os.Remove(big)
	for i := 0; i <= limits.DataFiles; i++ {
		os.WriteFile(filepath.Join(d, fmt.Sprintf("f%04d", i)), nil, 0o644)
	}
	if _, err := Dir(w, d); !errors.Is(err, ErrTooMany) {
		t.Fatalf("too many files: %v", err)
	}
	if err := os.Truncate(w, limits.WasmBytes+1); err != nil {
		t.Fatal(err)
	}
	os.Chmod(w, 0)
	if _, err := Dir(w, ""); !errors.Is(err, ErrTooBig) {
		t.Fatalf("a wasm past the limit: %v", err)
	}
	if _, err := Tar(good(), limits.WasmBytes+1, iotest.ErrReader(errors.New("read"))); !errors.Is(err, ErrTooBig) {
		t.Fatalf("Tar, a wasm past the limit: %v", err)
	}

	// A tar whose header claims more than the limit: refused at the header.
	var b bytes.Buffer
	tw := tar.NewWriter(&b)
	tw.WriteHeader(&tar.Header{Name: "big", Typeflag: tar.TypeReg, Size: limits.DataBytes + 1, Mode: 0o644})
	if _, err := Tar(good(), 1, bytes.NewReader(b.Bytes())); !errors.Is(err, ErrTooBig) {
		t.Fatalf("Tar, data past the limit: %v", err)
	}
	var hdrs []tar.Header
	for i := 0; i <= limits.DataFiles; i++ {
		hdrs = append(hdrs, tar.Header{Name: fmt.Sprintf("f%04d", i), Typeflag: tar.TypeReg})
	}
	if _, err := Tar(good(), 1, bytes.NewReader(tarOf(t, hdrs...))); !errors.Is(err, ErrTooMany) {
		t.Fatalf("Tar, too many files: %v", err)
	}
}

func good() string { return sum([]byte("w")) }

// A path can't be a file and a folder at once: no folder could hold the bot.
func TestAFileIsNotAlsoAFolder(t *testing.T) {
	good := sum([]byte("x"))
	for name, paths := range map[string][]string{
		"file then inside": {"a", "a/b"},
		"deeper":           {"a/b", "a/b/c/d"},
		"sorted apart":     {"a-b", "a", "a/c"},
		"inside then file": {"z/y", "z"},
	} {
		var files []File
		for _, p := range paths {
			files = append(files, File{p, 1, good})
		}
		if _, err := Sum(good, files); err == nil || !strings.Contains(err.Error(), "both a file and the folder") {
			t.Errorf("%s: %v", name, err)
		}
	}
	if _, err := Sum(good, []File{{"a-b", 1, good}, {"a/c", 1, good}, {"ab", 1, good}}); err != nil {
		t.Errorf("neighbours that aren't folders: %v", err)
	}
	inside := tarOf(t, tar.Header{Name: "a", Typeflag: tar.TypeReg, Linkname: "x"}, tar.Header{Name: "a/b", Typeflag: tar.TypeReg, Linkname: "y"})
	if _, err := Tar(good, 1, bytes.NewReader(inside)); err == nil || !strings.Contains(err.Error(), "both a file and") {
		t.Errorf("tar, a file and inside: %v", err)
	}
}

// badNames are data folders that some system can't hold, each with what the
// refusal says.
var badNames = map[string]struct {
	paths []string
	says  string
}{
	"an accented letter":             {[]string{"donn\u00e9es.bin"}, "plain ASCII"},
	"the same, written in two":       {[]string{"donne\u0301es.bin"}, "plain ASCII"},
	"not UTF-8":                      {[]string{"a\xffb"}, "plain ASCII"},
	"a control character":            {[]string{"a\x1bb"}, "a control character"},
	"a delete":                       {[]string{"a\x7fb"}, "a control character"},
	"less than":                      {[]string{"a<b"}, "holds a <"},
	"greater than":                   {[]string{"a>b"}, "holds a >"},
	"a colon":                        {[]string{"a:b"}, "holds a :"},
	"a quote":                        {[]string{`a"b`}, `holds a "`},
	"a bar":                          {[]string{"a|b"}, "holds a |"},
	"a question mark":                {[]string{"a?b"}, "holds a ?"},
	"a star":                         {[]string{"a*b"}, "holds a *"},
	"a backslash":                    {[]string{`a\b`}, `holds a \`},
	"a dot at the end":               {[]string{"a."}, "ends in a dot or a space"},
	"a space at the end":             {[]string{"a "}, "ends in a dot or a space"},
	"a folder with a dot at the end": {[]string{"a./b"}, "ends in a dot or a space"},
	"three dots":                     {[]string{"a/.../b"}, "ends in a dot or a space"},
	"a device":                       {[]string{"NUL"}, "device"},
	"a device in small letters":      {[]string{"a/con"}, "device"},
	"a device with an ending":        {[]string{"Aux.tar.gz"}, "device"},
	"a device, a space, an ending":   {[]string{"prn .bin"}, "device"},
	"a device as a folder":           {[]string{"com1/a"}, "device"},
	"the first port":                 {[]string{"COM0"}, "device"},
	"the last port":                  {[]string{"lpt9.x"}, "device"},
	"the console":                    {[]string{"conin$"}, "device"},
	"the console, out":               {[]string{"CONOUT$.log"}, "device"},
	"a short name":                   {[]string{"longfilename.bin", "LONGFI~1.BIN"}, "Windows short name"},
	"a short name of a folder":       {[]string{"longf~12/a"}, "Windows short name"},
	"a short name without an ending": {[]string{"A~1"}, "Windows short name"},
	"two files, one but for case":    {[]string{"A", "a"}, "differ only in case"},
	"the same, apart in the order":   {[]string{"Net.bin", "a", "b", "net.bin"}, "differ only in case"},
	"two folders, one but for case":  {[]string{"Data/x", "data/y"}, "differ only in case"},
	"a folder deeper":                {[]string{"a/b/Data/x", "a/b/data/c/y"}, "differ only in case"},
	"a file and a folder":            {[]string{"Data", "data/y"}, "differ only in case"},
}

func TestNamesSomeSystemCantHoldAreRefused(t *testing.T) {
	refused := func(t *testing.T, how string, err error, paths []string, says string) {
		t.Helper()
		if err == nil {
			t.Errorf("%s: %q taken", how, paths)
			return
		}
		if msg := err.Error(); !strings.Contains(msg, says) || !strings.Contains(msg, "rename") {
			t.Errorf("%s: %q: %q, want %q and what to do", how, paths, msg, says)
		}
	}
	for name, c := range badNames {
		t.Run(name, func(t *testing.T) {
			var files []File
			var entries []tar.Header
			for _, p := range c.paths {
				files = append(files, File{p, 1, good()})
				entries = append(entries, tar.Header{Name: p, Typeflag: tar.TypeReg, Linkname: "x"})
			}
			_, err := Sum(good(), files)
			refused(t, "Sum", err, c.paths, c.says)
			_, err = Tar(good(), 1, bytes.NewReader(tarOf(t, entries...)))
			refused(t, "Tar", err, c.paths, c.says)
			if runtime.GOOS != "linux" {
				return // other systems can't make every one of these
			}
			data := map[string]string{}
			for _, p := range c.paths {
				data[p] = "x"
			}
			w, d := write(t, []byte("w"), data)
			_, err = Dir(w, d)
			refused(t, "Dir", err, c.paths, c.says)
		})
	}
}

func TestOrdinaryNamesAreTaken(t *testing.T) {
	paths := []string{
		"weights.bin", "WEIGHTS.txt", "my net v1.2.bin", " led by a space", ".hidden", "..two", "a.b.c/d.e", "README",
		"Data/x", "Data/y", "Data/Data/x", "x/Data", "a-b_c+d=e,f;g@h#i$j%k&l'm(n)o[p]q{r}s~t!u^v`w",
		"console", "nul1", "com", "com10", "com1x.bin", "lpt", "auxiliary.txt", "my.nul", "CONIN", "conin$x",
		"file.txt~", "~1", "a~", "a~b1", "toolong~1", "a~1.json", "a~1.b.c", "x.a~1",
		"long/" + strings.Repeat("n", limits.PathBytes-len("long/")),
	}
	data := map[string]string{}
	var entries []tar.Header
	for _, p := range paths {
		data[p] = "x"
		entries = append(entries, tar.Header{Name: p, Typeflag: tar.TypeReg, Linkname: "x"})
	}
	w, d := write(t, []byte("w"), data)
	fromDir, err := Dir(w, d)
	if err != nil {
		t.Fatal(err)
	}
	fromTar, err := Tar(sum([]byte("w")), 1, bytes.NewReader(tarOf(t, entries...)))
	if err != nil {
		t.Fatal(err)
	}
	if len(fromDir.Files) != len(paths) || fromTar.Hex != fromDir.Hex {
		t.Fatalf("%d files of %d; the folder gives %s, its tar %s", len(fromDir.Files), len(paths), fromDir.Short(), fromTar.Short())
	}
}

// The folder docs/python.md makes, with Python's library and its notices.
func TestAPythonBotsFolderIsTaken(t *testing.T) {
	sdk := filepath.Join("..", "..", "sdk", "python")
	data := map[string]string{}
	for _, f := range []string{"perch/bot.py", "sdk.py", "stdlib.zip"} {
		b, err := os.ReadFile(filepath.Join(sdk, filepath.FromSlash(f)))
		if err != nil {
			t.Fatal(err)
		}
		data[filepath.Base(f)] = string(b)
	}
	notices, err := os.ReadDir(filepath.Join(sdk, "licenses"))
	if err != nil || len(notices) == 0 {
		t.Fatalf("%d notices, %v", len(notices), err)
	}
	for _, n := range notices {
		data["licenses/"+n.Name()] = "x"
	}
	w, d := write(t, []byte("w"), data)
	if p, err := Dir(w, d); err != nil || len(p.Files) != len(data) {
		t.Fatalf("%d files of %d, %v", len(p.Files), len(data), err)
	}
	// A coach may unpack the library instead.
	z, err := zip.OpenReader(filepath.Join(sdk, "stdlib.zip"))
	if err != nil {
		t.Fatal(err)
	}
	defer z.Close()
	var lib []File
	for _, f := range z.File {
		if !strings.HasSuffix(f.Name, "/") {
			lib = append(lib, File{f.Name, 1, good()})
		}
	}
	if len(lib) < 100 {
		t.Fatalf("only %d files in the library", len(lib))
	}
	if _, err := Sum(good(), lib); err != nil {
		t.Error(err)
	}
}

// The byte tally can't wrap: a size near the largest int64 is refused, not
// added into a negative total.
func TestTheTallyDoesNotOverflow(t *testing.T) {
	good := sum([]byte("x"))
	for _, sizes := range [][]int64{{1, math.MaxInt64}, {math.MaxInt64, math.MaxInt64}, {limits.DataBytes, 1}} {
		var files []File
		for i, s := range sizes {
			files = append(files, File{fmt.Sprintf("f%d", i), s, good})
		}
		if _, err := Sum(good, files); !errors.Is(err, ErrTooBig) {
			t.Errorf("%v: %v", sizes, err)
		}
	}
}

// A path past the limit is refused before its file is read: the file here
// can't be read, so only a refusal before reading passes.
func TestALongPathIsRefusedBeforeReading(t *testing.T) {
	long := strings.Repeat("p", limits.PathBytes+1)
	w, d := write(t, []byte("w"), map[string]string{long: "x"})
	os.Chmod(filepath.Join(d, long), 0)
	if _, err := Dir(w, d); err == nil || !strings.Contains(err.Error(), "over the limit of 200") {
		t.Fatalf("Dir: %v", err)
	}
	// A tar entry claiming a body it doesn't hold: reading it would fail.
	var b bytes.Buffer
	tw := tar.NewWriter(&b)
	tw.WriteHeader(&tar.Header{Name: long, Typeflag: tar.TypeReg, Size: 10, Mode: 0o644})
	if _, err := Tar(good(), 1, bytes.NewReader(b.Bytes())); err == nil || !strings.Contains(err.Error(), "over the limit of 200") {
		t.Fatalf("Tar: %v", err)
	}
}
