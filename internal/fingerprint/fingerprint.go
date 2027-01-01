// Package fingerprint names a bot by its files: the one place a bot's
// fingerprint is computed, for the CLI (from a wasm file and a data
// folder) and for the server (from an upload's wasm and data.tar).
//
// The fingerprint is the lowercase hex SHA-256 of
//
//	obpl-fp-v1\n
//	<hex SHA-256 of the wasm>\n
//	<path>\t<size>\t<hex SHA-256>\n   one line per data file, sorted by path
//
// where a path is the file's slash-separated path inside the data folder.
// People see its first 12 hex digits (Short); the API uses all 64.
package fingerprint

import (
	"archive/tar"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"github.com/open-bot-poker-league/botpoker/internal/limits"
)

// Header is the first line of what is hashed; a change to the scheme
// changes it.
const Header = "obpl-fp-v1"

// ShortLen is how many hex digits of a fingerprint people are shown.
const ShortLen = 12

// File is one data file: its path inside the data folder (slash-separated),
// its size in bytes and its hex SHA-256.
type File struct {
	Path   string
	Size   int64
	SHA256 string
}

// Print is a bot's fingerprint and what it was computed from.
type Print struct {
	Hex       string // the fingerprint, 64 lowercase hex digits
	Wasm      string // the wasm's hex SHA-256
	WasmBytes int64
	Files     []File // sorted by Path
	DataBytes int64  // the data files' sizes added up
}

// Short is the fingerprint as people see it.
func (p Print) Short() string { return Short(p.Hex) }

// Short is the first 12 hex digits of fingerprint fp (all of it if shorter).
func Short(fp string) string {
	if len(fp) < ShortLen {
		return fp
	}
	return fp[:ShortLen]
}

// Valid says whether s is a whole fingerprint: 64 lowercase hex digits.
func Valid(s string) bool { return isHex64(s) }

func isHex64(s string) bool {
	if len(s) != 64 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f') {
			return false
		}
	}
	return true
}

// ErrTooBig is wrapped by the error for a wasm over limits.WasmBytes or
// data over limits.DataBytes in all; ErrTooMany by the error for more than
// limits.DataFiles data files. Dir, Tar and Sum stop at the first file past
// a limit.
var (
	ErrTooBig  = errors.New("over the size limit")
	ErrTooMany = errors.New("too many data files")
	// ErrNotFolder and ErrNotFile: a path named on the command line is the
	// wrong kind, a file given as the data folder or a folder as the wasm.
	ErrNotFolder = errors.New("not a folder")
	ErrNotFile   = errors.New("not a file")
)

// CheckPath refuses a data path that not every system can hold: a bot is
// published from one computer and unpacked on all the others. It must be
// relative, slash-separated and clean (no "." or ".." parts, no empty parts,
// no trailing slash) and at most limits.PathBytes bytes long. It may hold
// only printable ASCII, since an accented letter can be written in two ways
// that Mac and Windows treat differently, and none of the characters Windows
// takes for its own. None of its parts may end in a dot or a space, which
// Windows drops, have the form of a Windows short name, or be the name of a
// Windows device.
//
// Two paths that differ only in case are refused too, by Sum, which sees all
// of them.
func CheckPath(p string) error {
	switch {
	case p == "" || p == ".":
		return errors.New("an empty data path")
	case len(p) > limits.PathBytes:
		return fmt.Errorf("data path %.40q... is %d bytes long, over the limit of %d: give it a shorter name", p, len(p), limits.PathBytes)
	case strings.HasPrefix(p, "/"):
		return fmt.Errorf("data path %q is absolute", p)
	case path.Clean(p) != p:
		return fmt.Errorf("data path %q is not clean (no ./, .., // or trailing /)", p)
	case p == ".." || strings.HasPrefix(p, "../"):
		return fmt.Errorf("data path %q leaves the data folder", p)
	}
	for _, c := range p {
		if c < ' ' || c == '\x7f' {
			return fmt.Errorf("data path %q holds %q, a control character: rename it", p, c)
		}
		if c > '~' {
			return fmt.Errorf("data path %q holds %q, which isn't plain ASCII and may not work on every system: rename it", p, c)
		}
		if strings.ContainsRune(`<>:"|?*\`, c) {
			return fmt.Errorf("data path %q holds a %c, which Windows doesn't allow in a name: rename it", p, c)
		}
	}
	for part := range strings.SplitSeq(p, "/") {
		if strings.HasSuffix(part, ".") || strings.HasSuffix(part, " ") {
			return fmt.Errorf("data path %q: %q ends in a dot or a space, which Windows drops: rename it", p, part)
		}
		if isShortName(part) {
			return fmt.Errorf("data path %q: %q has the form of a Windows short name, and Windows may already use it for a longer one: rename it", p, part)
		}
		if isDevice(part) {
			return fmt.Errorf("data path %q: %q is the name of a device on Windows, with any ending: rename it", p, part)
		}
	}
	return nil
}

// isShortName says whether name has the form of the short names Windows makes
// for longer ones, such as LONGFI~1.BIN for longfilename.bin: at most eight
// characters that end in ~ and digits, and at most three after the only dot.
func isShortName(name string) bool {
	stem, ending, _ := strings.Cut(name, ".")
	i := strings.LastIndexByte(stem, '~')
	return i > 0 && i < len(stem)-1 && len(stem) <= 8 && strings.Trim(stem[i+1:], "0123456789") == "" &&
		len(ending) <= 3 && !strings.Contains(ending, ".")
}

// isDevice says whether Windows takes name for one of its devices, whatever
// its case and whatever follows its first dot: "nul", "Aux.txt", "com1 .bin".
func isDevice(name string) bool {
	stem, _, _ := strings.Cut(name, ".")
	stem = strings.ToUpper(strings.TrimRight(stem, " "))
	switch stem {
	case "CON", "PRN", "AUX", "NUL", "CONIN$", "CONOUT$":
		return true
	}
	return len(stem) == 4 && (stem[:3] == "COM" || stem[:3] == "LPT") && '0' <= stem[3] && stem[3] <= '9'
}

// spellings holds paths and the folders they lie in, as they were first
// spelled, by their lower-case form.
type spellings map[string]string

// add takes in path and its folders, and refuses one that differs only in
// case from one it holds: Windows and Mac take the two for one.
func (s spellings) add(path string) error {
	for p := path; p != ""; p = parent(p) {
		first, ok := s[strings.ToLower(p)]
		if !ok {
			s[strings.ToLower(p)] = p
			continue
		}
		if first != p {
			return fmt.Errorf("data paths %q and %q differ only in case, and Windows and Mac take them for one: rename one of them", first, p)
		}
		return nil // held, and so are its folders
	}
	return nil
}

// Sum is the fingerprint of a wasm with SHA-256 wasm (hex) and data files.
// The files may come in any order; Sum sorts a copy. A bad path, a repeated
// path, two that differ only in case, a negative size, a SHA-256 that isn't 64 lowercase hex digits or
// data past a limit is an error.
func Sum(wasm string, files []File) (string, error) {
	if !isHex64(wasm) {
		return "", fmt.Errorf("wasm SHA-256 %q is not 64 lowercase hex digits", wasm)
	}
	var t tally
	for _, f := range files {
		if err := t.add(f.Size); err != nil {
			return "", err
		}
	}
	sorted := append([]File(nil), files...)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i].Path < sorted[j].Path })
	isFile := make(map[string]bool, len(sorted))
	for _, f := range sorted {
		isFile[f.Path] = true
	}
	spelled := spellings{}
	h := sha256.New()
	io.WriteString(h, Header+"\n"+wasm+"\n")
	for i, f := range sorted {
		if err := CheckPath(f.Path); err != nil {
			return "", err
		}
		if i > 0 && sorted[i-1].Path == f.Path {
			return "", fmt.Errorf("data path %q appears twice", f.Path)
		}
		if !isHex64(f.SHA256) {
			return "", fmt.Errorf("data file %q: SHA-256 %q is not 64 lowercase hex digits", f.Path, f.SHA256)
		}
		if err := notAFolder(f.Path, isFile); err != nil {
			return "", err
		}
		if err := spelled.add(f.Path); err != nil {
			return "", err
		}
		io.WriteString(h, f.Path+"\t"+strconv.FormatInt(f.Size, 10)+"\t"+f.SHA256+"\n")
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// Dir is the fingerprint of the wasm file at wasmPath with the data folder
// dataDir ("" for none: the same as an empty folder). Every regular file
// under dataDir counts; a symlink or any other kind of file is refused,
// not followed.
func Dir(wasmPath, dataDir string) (Print, error) {
	var p Print
	var err error
	if fi, err := os.Stat(wasmPath); err != nil {
		return Print{}, fmt.Errorf("the wasm: %w", err)
	} else if !fi.Mode().IsRegular() {
		return Print{}, fmt.Errorf("the wasm %s: %w", wasmPath, ErrNotFile)
	} else if err := checkWasm(fi.Size()); err != nil {
		return Print{}, err
	}
	if p.Wasm, p.WasmBytes, err = hashFile(wasmPath); err != nil {
		return Print{}, fmt.Errorf("the wasm: %w", err)
	}
	var t tally
	if dataDir != "" {
		err = filepath.WalkDir(dataDir, func(full string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if full == dataDir {
				if !d.IsDir() {
					return fmt.Errorf("data %s: %w", dataDir, ErrNotFolder)
				}
				return nil
			}
			rel, err := filepath.Rel(dataDir, full)
			if err != nil {
				return err
			}
			rel = filepath.ToSlash(rel)
			switch {
			case d.IsDir():
				// An empty folder isn't compared with the others for its
				// case: botpoker uploads files only, so it reaches nobody.
				return CheckPath(rel)
			case !d.Type().IsRegular():
				return fmt.Errorf("data %s: %s is not a regular file (symlinks and devices are not taken)", dataDir, rel)
			}
			if err := CheckPath(rel); err != nil {
				return err
			}
			fi, err := d.Info()
			if err != nil {
				return err
			}
			if err := t.add(fi.Size()); err != nil {
				return err
			}
			sum, n, err := hashFile(full)
			if err != nil {
				return err
			}
			p.Files = append(p.Files, File{Path: rel, Size: n, SHA256: sum})
			return nil
		})
		if err != nil {
			return Print{}, err
		}
	}
	return finish(p)
}

// Tar is the fingerprint of a wasm with SHA-256 wasm (hex) and size
// wasmBytes, and the data folder in the tar stream r (an upload's
// data.tar): Sum of wasm and TarFiles(r).
func Tar(wasm string, wasmBytes int64, r io.Reader) (Print, error) {
	if err := checkWasm(wasmBytes); err != nil {
		return Print{}, err // before reading r
	}
	files, err := TarFiles(r)
	if err != nil {
		return Print{}, err
	}
	return Files(wasm, wasmBytes, files)
}

// Files is the fingerprint of a wasm with SHA-256 wasm (hex) and size
// wasmBytes, and the data files files (from TarFiles).
func Files(wasm string, wasmBytes int64, files []File) (Print, error) {
	if err := checkWasm(wasmBytes); err != nil {
		return Print{}, err
	}
	return finish(Print{Wasm: wasm, WasmBytes: wasmBytes, Files: append([]File(nil), files...)})
}

// TarFiles reads the data folder in the tar stream r (an upload's
// data.tar) to its end, giving back its files: the regular files, at their
// paths with any leading "./" taken off. Any other entry is refused, as is a
// path Dir would refuse. That goes for folders too, all but the data folder
// itself: files bring the folders they lie in, and nothing limits how many
// empty ones a tar could hold. It reads r once, front to back, so an upload
// can be checked as it arrives. Files checks the paths against each other.
func TarFiles(r io.Reader) ([]File, error) {
	var files []File
	var t tally
	tr := tar.NewReader(r)
	for {
		hd, err := tr.Next()
		if err == io.EOF {
			return files, nil
		}
		if err != nil {
			return nil, fmt.Errorf("data.tar: %w", err)
		}
		name := strings.TrimPrefix(hd.Name, "./")
		switch hd.Typeflag {
		case tar.TypeDir:
			if name = strings.TrimSuffix(name, "/"); name != "" && name != "." {
				return nil, fmt.Errorf("data.tar: %.*q is a folder: send files only", limits.PathBytes, hd.Name)
			}
			continue
		case tar.TypeReg:
		default:
			return nil, fmt.Errorf("data.tar: %s is not a regular file", hd.Name)
		}
		if err := CheckPath(name); err != nil {
			return nil, fmt.Errorf("data.tar: %w", err)
		}
		if err := t.add(hd.Size); err != nil {
			return nil, err
		}
		h := sha256.New()
		n, err := io.Copy(h, tr)
		if err != nil {
			return nil, fmt.Errorf("data.tar: %s: %w", hd.Name, err)
		}
		files = append(files, File{Path: name, Size: n, SHA256: hex.EncodeToString(h.Sum(nil))})
	}
}

func finish(p Print) (Print, error) {
	sort.Slice(p.Files, func(i, j int) bool { return p.Files[i].Path < p.Files[j].Path })
	p.DataBytes = 0
	for _, f := range p.Files {
		p.DataBytes += f.Size
	}
	hx, err := Sum(p.Wasm, p.Files)
	if err != nil {
		return Print{}, err
	}
	p.Hex = hx
	return p, nil
}

// parent is the folder path lies in: "a/b/c" is in "a/b"; "a" in "".
func parent(path string) string {
	if i := strings.LastIndexByte(path, '/'); i >= 0 {
		return path[:i]
	}
	return ""
}

// notAFolder refuses path when one of the folders it lies in is a file
// too ("a" and "a/b"): no folder can hold both, so such a bot could not be
// unpacked.
func notAFolder(path string, isFile map[string]bool) error {
	for i := strings.LastIndexByte(path, '/'); i > 0; i = strings.LastIndexByte(path[:i], '/') {
		if isFile[path[:i]] {
			return fmt.Errorf("data path %q is both a file and the folder of %q", path[:i], path)
		}
	}
	return nil
}

// checkWasm refuses a wasm of n bytes over limits.WasmBytes.
func checkWasm(n int64) error {
	if n > limits.WasmBytes {
		return fmt.Errorf("the wasm is %d bytes, over the limit of %d (%d MiB): %w", n, limits.WasmBytes, limits.WasmBytes>>20, ErrTooBig)
	}
	return nil
}

// tally counts data files and their bytes against the limits.
type tally struct {
	files int
	bytes int64
}

func (t *tally) add(size int64) error {
	if size < 0 {
		return fmt.Errorf("a data file has size %d", size)
	}
	switch {
	case t.files >= limits.DataFiles:
		return fmt.Errorf("the data holds more than %d files, the limit: %w", limits.DataFiles, ErrTooMany)
	case size > limits.DataBytes-t.bytes: // compared before adding, so no sum overflows
		return fmt.Errorf("the data holds more than %d bytes (%d GiB) in all, the limit: %w", int64(limits.DataBytes), limits.DataBytes>>30, ErrTooBig)
	}
	t.files++
	t.bytes += size
	return nil
}

func hashFile(name string) (string, int64, error) {
	f, err := os.Open(name)
	if err != nil {
		return "", 0, err
	}
	defer f.Close()
	h := sha256.New()
	n, err := io.Copy(h, f)
	if err != nil {
		return "", 0, err
	}
	return hex.EncodeToString(h.Sum(nil)), n, nil
}
