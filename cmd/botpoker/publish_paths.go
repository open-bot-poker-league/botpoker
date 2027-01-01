package main

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"github.com/open-bot-poker-league/botpoker/internal/fingerprint"
)

// Look for an absolute home directory prefix, not a relative path or a
// component in a URL or module name. The first group is the part to show;
// do not print the rest of the file path from the artifact. The Windows
// spelling also takes forward slashes and doubled backslashes (JSON),
// and drive paths mounted in WSL or MSYS.
var homePrefix = regexp.MustCompile(`[^\pL\pN_./\\-]((?:/(?:var/|usr/|export/)?home/|(?:(?:/mnt)?/[A-Za-z])?/Users/)[\pL\pM\pN_. $@-]{1,128}/|/root/|(?i:[a-z]:[/\\]{1,2}(?:Users|Documents and Settings)[/\\]{1,2})[\pL\pM\pN_. $@-]{1,128}[/\\]{1,2})`)

// embeddedHomePath checks the wasm and the regular data files already
// enumerated and sized by the publish check. These are hints from literal
// bytes, not a guarantee that the files contain no private information.
func embeddedHomePath(ctx context.Context, wasm, data string, print fingerprint.Print) (string, error) {
	home, _ := os.UserHomeDir()
	warning := func(path, label string, size int64, advice string) (string, error) {
		f, err := os.Open(path)
		if err != nil {
			return "", err
		}
		defer f.Close()
		found, err := scanHomePath(ctx, io.LimitReader(f, size), home)
		if err != nil {
			return "", fmt.Errorf("checking %s for a home path: %w", path, err)
		}
		if found == "" {
			return "", nil
		}
		return fmt.Sprintf("%+q contains a possible home folder path: %+q. %s", label, found, advice), nil
	}
	if hit, err := warning(wasm, filepath.Base(wasm), print.WasmBytes, "If it's a Go bot, rebuild with -trimpath and use a relative replace in go.mod, to a folder beside the bot's"); hit != "" || err != nil {
		return hit, err
	}
	for _, f := range print.Files {
		if hit, err := warning(filepath.Join(data, filepath.FromSlash(f.Path)), f.Path, f.Size, "Remove the path from the data file"); hit != "" || err != nil {
			return hit, err
		}
	}
	return "", nil
}

// hiddenFiles is a warning if a data file, or a folder it is in, has a name
// that starts with a dot: its owner may not know it is there.
func hiddenFiles(files []fingerprint.File) string {
	const most = 5
	var names []string
	for _, f := range files {
		if strings.HasPrefix(f.Path, ".") || strings.Contains(f.Path, "/.") {
			names = append(names, strconv.Quote(f.Path))
		}
	}
	if len(names) == 0 {
		return ""
	}
	list := strings.Join(names[:min(len(names), most)], ", ")
	if more := len(names) - most; more > 0 {
		list += fmt.Sprintf(" and %d more", more)
	}
	return fmt.Sprintf("the data folder has hidden files, and they would be published: %s. Take them out, or use --anyway if the bot needs them.", list)
}

// relativeHome finds a relative replace of go.mod that leads through this
// computer's own home folder, as Go writes it into a bot: a line "=>", tab,
// path, tab. A bot outside the home folder has ../../home/ann/sdk there. Any
// other relative path is left alone, for it can be a link or a name.
func relativeHome(block []byte, home []string) string {
	if len(home) < 2 {
		return "" // /root and the like name nobody
	}
	for {
		_, after, ok := bytes.Cut(block, []byte("=>\t"))
		if !ok {
			return ""
		}
		block = after
		line, _, ok := bytes.Cut(after, []byte("\t"))
		if !ok {
			return "" // cut off here: the next block has all of it
		}
		typed := strings.ReplaceAll(string(line), `\`, "/")
		if hit := relativeHomePrefix(typed, home); hit != "" {
			return hit
		}
		if clean := path.Clean(typed); clean != typed {
			if hit := relativeHomePrefix(clean, home); hit != "" {
				return hit
			}
		}
	}
}

func relativeHomePrefix(candidate string, home []string) string {
	at := 0
	for strings.HasPrefix(candidate[at:], "../") {
		at += len("../")
	}
	if at == 0 {
		return ""
	}
	for i := range home {
		way := strings.Join(home[i:], "/") + "/"
		if rest := candidate[at:] + "/"; len(rest) >= len(way) && strings.EqualFold(rest[:len(way)], way) {
			return candidate[:at] + rest[:len(way)]
		}
	}
	return ""
}

func scanHomePath(ctx context.Context, r io.Reader, home string) (string, error) {
	// Also recognize this computer's own home if it lives outside the
	// usual roots, in the native and slash-separated spellings.
	var local, slash []byte
	var parts []string
	named := false // its path is long enough to be nothing else, whatever it follows
	if filepath.IsAbs(home) {
		clean := filepath.Clean(home)
		if clean != filepath.VolumeName(clean)+string(filepath.Separator) {
			local = []byte(clean + string(filepath.Separator))
			parts = strings.Split(strings.Trim(filepath.ToSlash(clean[len(filepath.VolumeName(clean)):]), "/"), "/")
			named = strings.Count(clean[len(filepath.VolumeName(clean)):], string(filepath.Separator)) > 1
			if filepath.Separator != '/' {
				slash = []byte(filepath.ToSlash(string(local)))
			}
		}
	}
	const chunk = 64 << 10
	// Keep more than a full match (128 four-byte runes plus the prefix),
	// including the delimiter, for paths split across reads.
	overlap := max(1024, len(local)+1)
	buf := make([]byte, chunk+overlap)
	keep := 1 // a delimiter before the first byte of the file
	for {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		n, err := io.ReadFull(r, buf[keep:keep+chunk])
		block := buf[:keep+n]
		// Most blocks are binary data or code with none of the root spellings.
		if bytes.Contains(block, []byte("/home/")) || bytes.Contains(block, []byte("/Users/")) || bytes.Contains(block, []byte("/root/")) || bytes.Contains(block, []byte(`:\`)) || bytes.Contains(block, []byte(":/")) {
			if m := homePrefix.FindSubmatchIndex(block); m != nil {
				return string(block[m[2]:m[3]]), nil
			}
		}
		for _, prefix := range [][]byte{local, slash} {
			if hit := literalHome(block, prefix, named); hit != "" {
				return hit, nil
			}
		}
		if hit := relativeHome(block, parts); hit != "" {
			return hit, nil
		}
		switch err {
		case io.EOF, io.ErrUnexpectedEOF:
			return "", nil
		case nil:
			keep = copy(buf, block[len(block)-min(len(block), overlap):])
		default:
			return "", err
		}
	}
}

// The extra byte before the path distinguishes an absolute path from a
// relative or URL path. A letter or digit there can also be the end of another
// string, as compilers pack them: it counts only if named is false. block
// always starts with a sentinel or overlap.
func literalHome(block, prefix []byte, named bool) string {
	if len(prefix) == 0 {
		return ""
	}
	for start := 1; start < len(block); {
		i := bytes.Index(block[start:], prefix)
		if i < 0 {
			break
		}
		i += start
		switch before := block[i-1]; {
		case !named && (before >= 'a' && before <= 'z' || before >= 'A' && before <= 'Z' || before >= '0' && before <= '9'), bytes.ContainsRune([]byte("_./\\-"), rune(before)):
			start = i + 1
		default:
			return string(block[i : i+len(prefix)])
		}
	}
	return ""
}
