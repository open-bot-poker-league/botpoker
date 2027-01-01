package main

import (
	"strings"
	"testing"
)

func TestPublishRequiresNewLabelFormat(t *testing.T) {
	p, _, env := setup(t)
	wasm := bots(t)["six"]
	for _, c := range []struct{ name, version, want string }{
		{"Fish 🐟", "1.0.0", "--name: the name must"},
		{"Fish", "01.2.3", "--version: the version must"},
	} {
		if code, _, err := env.botpoker("publish", wasm, "--name", c.name, "--version", c.version); code != exitUsage || !strings.Contains(err, c.want) {
			t.Errorf("publish %q %q: exit %d, stderr %q; want usage error containing %q", c.name, c.version, code, err, c.want)
		}
	}
	if p.posts != 0 {
		t.Fatalf("sent %d uploads", p.posts)
	}
}
