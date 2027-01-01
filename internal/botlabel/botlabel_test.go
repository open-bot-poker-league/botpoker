package botlabel

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/open-bot-poker-league/botpoker/internal/limits"
)

func TestNewPublishLabels(t *testing.T) {
	for _, c := range []struct {
		check          func(string) error
		takes, refuses []string
	}{
		{CheckName, []string{"A", "Fish 2-_", strings.Repeat("a", limits.LabelRunes)}, []string{"", " Pike", "Pike ", "2Pike", "Pïke", "Pike ♠", "A.B", "a\nb", "a\x1b", "a\u202e", "a\xff", strings.Repeat("a", limits.LabelRunes+1)}},
		{CheckVersion, []string{"0.0.0", "10.2.300", "1.2." + strings.Repeat("9", limits.LabelRunes-4)}, []string{"", "1", "1.2", "1.2.3.4", "v1.2.3", "1.2.3-beta", "1.2.3+build", "1.02.3", "1.2.03", "00.0.0", "1.2.-3", "1.2.٣", "1.2.3 ", "1.2." + strings.Repeat("9", limits.LabelRunes-3)}},
	} {
		for _, v := range c.takes {
			if err := c.check(v); err != nil {
				t.Errorf("rejects %q: %v", v, err)
			}
		}
		for _, v := range c.refuses {
			if err := c.check(v); err == nil {
				t.Errorf("accepts %q", v)
			}
		}
	}
}

func TestShow(t *testing.T) {
	for _, c := range []struct{ in, out string }{
		{"Pike", "Pike"},
		{"Pike\nbotpoker: you won", `Pike\nbotpoker: you won`},
		{"\x1b]52;c;aGk=\x07\x1b[2K\r", `\x1b]52;c;aGk=\x07\x1b[2K\r`},
		{"a\u202eb\u2028", `a\u202eb\u2028`},
		{"a\xffb", `a\xffb`},
		{"a\ufffdb", "a\ufffdb"},
		{strings.Repeat("v", 400), strings.Repeat("v", limits.LabelRunes) + "…"},
		{strings.Repeat("v", limits.LabelRunes), strings.Repeat("v", limits.LabelRunes)},
	} {
		if got := Show(c.in); got != c.out {
			t.Errorf("Show(%q) = %q, want %q", c.in, got, c.out)
		}
		if strings.ContainsFunc(Show(c.in), unsafe) {
			t.Errorf("Show(%q) holds a unsafe character", c.in)
		}
	}
}

func TestQuote(t *testing.T) {
	for _, c := range []struct{ in, out string }{
		{"Pike", `"Pike"`},
		{`say "hi" \o/`, `"say \"hi\" \\o/"`},
		{"\x1b]52;c;aGk=\x07\x1b[2K\r", `"\x1b]52;c;aGk=\a\x1b[2K\r"`},
		{"a\u202eb\u2028", `"a\u202eb\u2028"`},
		{"a\xffb", `"a\xffb"`},
		{strings.Repeat("v", limits.LabelRunes+1), `"` + strings.Repeat("v", limits.LabelRunes) + `…"`},
		{strings.Repeat("v", limits.LabelRunes), `"` + strings.Repeat("v", limits.LabelRunes) + `"`},
		{strings.Repeat("\xff", limits.LabelRunes+1), `"` + strings.Repeat(`\xff`, limits.LabelRunes) + `…"`},
	} {
		if got := Quote(c.in); got != c.out {
			t.Errorf("Quote(%q) = %s, want %s", c.in, got, c.out)
		}
		if strings.ContainsFunc(Quote(c.in), unsafe) {
			t.Errorf("Quote(%q) holds a unsafe character", c.in)
		}
	}
}

func TestEscapeKeepsTheLength(t *testing.T) {
	in := strings.Repeat("a\x1b", 100)
	if got, want := Escape(in), strings.Repeat(`a\x1b`, 100); got != want {
		t.Fatalf("Escape = %q", got)
	}
	if got := Escape("line one, plain"); got != "line one, plain" {
		t.Fatalf("Escape changed plain text: %q", got)
	}
}

func TestEscapeJSON(t *testing.T) {
	const bad = "\u009b2J \u202e \u200b \x7f \U000e0001 \u2028"
	plain := "{\n\t\"a\": \"Jos\u00e9 \u00b1 \\u001b \\n\"\n}\n"
	if got := EscapeJSON([]byte(plain)); string(got) != plain {
		t.Errorf("harmless text changed: %q", got)
	}
	got := EscapeJSON([]byte(`{"a":"` + bad + "\x9b" + `","b":"é"}`))
	if want := `{"a":"\u009b2J \u202e \u200b \u007f \udb40\udc01 \u2028\ufffd","b":"é"}`; string(got) != want {
		t.Errorf("got  %s\nwant %s", got, want)
	}
	var v struct{ A, B string }
	if err := json.Unmarshal(got, &v); err != nil || v.A != bad+"\ufffd" || v.B != "é" {
		t.Errorf("read back as %q, %v", v, err)
	}
}
