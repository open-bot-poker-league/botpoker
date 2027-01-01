// Package botlabel checks a published bot's name and version, and shows text
// another coach wrote (a bot's name and version, a coach's name) safely on
// a terminal. botpoker publish and the server's upload refuse the same
// labels with CheckName and CheckVersion. Show and Escape make any text
// printable: a server may hold labels from before these checks.
package botlabel

import (
	"bytes"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf16"
	"unicode/utf8"

	"github.com/open-bot-poker-league/botpoker/internal/limits"
)

// unsafe is what a label may not hold: control characters (Cc: newline,
// tab, the escape that starts a terminal's codes), format characters (Cf:
// the right-to-left override, zero-width spaces and joiners), and the
// Unicode line and paragraph separators (Zl, Zp), which break a line as a
// newline does.
func unsafe(r rune) bool {
	return unicode.In(r, unicode.Cc, unicode.Cf, unicode.Zl, unicode.Zp)
}

// These rules apply to new publishes, not stored labels or local names.
const (
	NameRule    = "up to 40 ASCII letters, digits, spaces, - and _, starting with a letter and not ending with a space"
	VersionRule = "three numbers, like 1.0.0, with no leading zeros, v prefix or endings, and at most 40 characters total"
)

var (
	nameShape    = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9 _-]*$`)
	versionShape = regexp.MustCompile(`^(0|[1-9][0-9]*)(\.(0|[1-9][0-9]*)){2}$`)
)

// CheckName accepts the name of a new publish.
func CheckName(name string) error {
	if len(name) > limits.LabelRunes || !nameShape.MatchString(name) || strings.HasSuffix(name, " ") {
		return fmt.Errorf("the name must be %s", NameRule)
	}
	return nil
}

// CheckVersion accepts the version of a new publish. It checks the spelling,
// not the numeric value of each part.
func CheckVersion(version string) error {
	if len(version) > limits.LabelRunes || !versionShape.MatchString(version) {
		return fmt.Errorf("the version must be %s", VersionRule)
	}
	return nil
}

// Show is s as a terminal may print it: Escape(s), cut to
// limits.LabelRunes characters and an ellipsis when it is longer. A valid
// new publish label is shown as it is.
func Show(s string) string {
	cut, more := cut(s)
	if more {
		return Escape(cut) + "…"
	}
	return Escape(cut)
}

// Quote is s as a Go-quoted string, as fmt's %q writes it, cut as Show
// cuts it: the ellipsis inside the quotes. %q escapes what Escape does
// and the quote and backslash besides; a label printed quoted goes
// through Quote, never %q alone, which does not cut.
func Quote(s string) string {
	cut, more := cut(s)
	if more {
		cut += "…"
	}
	return strconv.Quote(cut)
}

// cut is s's first limits.LabelRunes characters, and whether s has more.
// A byte that is not UTF-8 counts as one character.
func cut(s string) (string, bool) {
	n := 0
	for i := range s {
		if n == limits.LabelRunes {
			return s[:i], true
		}
		n++
	}
	return s, false
}

// Escape is s with each unsafe character, and each byte that is
// not UTF-8, written as an escape (\n, \x1b, \u202e, \xff): text another
// coach or a server wrote, made safe to print whatever its length.
func Escape(s string) string {
	if utf8.ValidString(s) && !strings.ContainsFunc(s, unsafe) {
		return s
	}
	var b strings.Builder
	for i, r := range s {
		switch {
		case r == utf8.RuneError && !strings.HasPrefix(s[i:], "\uFFFD"):
			fmt.Fprintf(&b, "\\x%02x", s[i])
		case unsafe(r):
			b.WriteString(escape(r))
		default:
			b.WriteRune(r)
		}
	}
	return b.String()
}

// EscapeJSON is b, a JSON text, with each unsafe character in its strings
// written as \u and four digits, so that it means the same and is safe to
// print. A byte that is not UTF-8 becomes \ufffd, as it does when b is read.
func EscapeJSON(b []byte) []byte {
	if !bytes.ContainsFunc(b, func(r rune) bool { return r >= 0x7f }) {
		return b
	}
	out := make([]byte, 0, len(b))
	for len(b) > 0 {
		r, n := utf8.DecodeRune(b)
		switch {
		case r == utf8.RuneError && n == 1:
			out = append(out, `\ufffd`...)
		case r >= 0x7f && unsafe(r): // below, only the white space between values
			for _, u := range utf16.AppendRune(nil, r) {
				out = fmt.Appendf(out, `\u%04x`, u)
			}
		default:
			out = append(out, b[:n]...)
		}
		b = b[n:]
	}
	return out
}

// escape is r as Go writes it in a quoted string: \n, \t, \x1b, \u202e.
func escape(r rune) string {
	switch r {
	case '\n':
		return `\n`
	case '\r':
		return `\r`
	case '\t':
		return `\t`
	}
	if r < 0x80 {
		return fmt.Sprintf(`\x%02x`, r)
	}
	if r <= 0xffff {
		return fmt.Sprintf(`\u%04x`, r)
	}
	return fmt.Sprintf(`\U%08x`, r)
}
