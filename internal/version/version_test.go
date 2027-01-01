package version

import "testing"

func TestParse(t *testing.T) {
	for s, want := range map[string]bool{
		"0.1.0": true, "10.20.30": true, "0.0.0": true, "999999.0.1": true,
		"": false, "1.2": false, "1.2.3.4": false, "v1.2.3": false, "1.2.3-rc1": false, "1.2.3+b": false,
		"1..3": false, "-1.2.3": false, "+1.2.3": false, "1.2.x": false, "1000000.0.0": false, " 1.2.3": false,
		"00.1.0": false, "0.01.0": false, "0.1.00": false, "10.0.10": true,
	} {
		if _, ok := Parse(s); ok != want {
			t.Errorf("Parse(%q) ok %v, want %v", s, ok, want)
		}
	}
}

func TestOlder(t *testing.T) {
	for _, c := range []struct {
		a, b string
		want bool
	}{
		{"0.1.0", "0.2.0", true}, {"0.2.0", "0.1.0", false}, {"0.2.0", "0.2.0", false},
		{"0.9.0", "0.10.0", true}, {"1.0.0", "0.99.99", false}, {"0.1.9", "0.2.0", true},
		{"0.1.0", "1.0.0", true}, {"2.0.0", "10.0.0", true}, {"0.1.0", "junk", false}, {"junk", "0.1.0", false},
	} {
		if got := Older(c.a, c.b); got != c.want {
			t.Errorf("Older(%q, %q) = %v", c.a, c.b, got)
		}
	}
}
