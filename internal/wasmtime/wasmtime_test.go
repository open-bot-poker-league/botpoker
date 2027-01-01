package wasmtime

import (
	"fmt"
	"runtime/debug"
	"testing"
)

// oldest is the oldest Wasmtime a bot may run in, for each major version
// that has one: the first release with every security fix known when this
// list was last changed. A major version between these has none that is
// allowed; one newer than all of these was made after the fixes.
//
// When Wasmtime publishes a fix that matters to bots, raise these first: the
// test then fails until the binding is updated.
var oldest = map[int]string{
	48: "v48.0.12",
	51: "v51.0.2",
	52: "v52.0.1",
}

// check is nil if Wasmtime version v ("v48.0.12") is one a bot may run in.
func check(v string) error {
	major, minor, patch, err := parse(v)
	if err != nil {
		return err
	}
	newest := 0
	for m := range oldest {
		newest = max(newest, m)
	}
	first, ok := oldest[major]
	switch {
	case major > newest:
		return nil
	case !ok:
		return fmt.Errorf("Wasmtime %s: no release of major version %d is known to have the security fixes", v, major)
	}
	_, m, p, err := parse(first)
	if err != nil {
		return err
	}
	if minor < m || minor == m && patch < p {
		return fmt.Errorf("Wasmtime %s lacks security fixes: %s is the oldest allowed of its major version", v, first)
	}
	return nil
}

func parse(v string) (major, minor, patch int, err error) {
	if n, _ := fmt.Sscanf(v, "v%d.%d.%d", &major, &minor, &patch); n != 3 || v != fmt.Sprintf("v%d.%d.%d", major, minor, patch) {
		return 0, 0, 0, fmt.Errorf("%q is not a released version of Wasmtime", v)
	}
	return major, minor, patch, nil
}

// The Wasmtime this repository builds with has the security fixes. The
// binding's version is that of the library in it, whose contents go.sum pins.
func TestWasmtimeHasTheSecurityFixes(t *testing.T) {
	info, ok := debug.ReadBuildInfo()
	if !ok {
		t.Fatal("this test binary has no build info")
	}
	for _, d := range info.Deps {
		if d.Path != Path {
			continue
		}
		if d.Replace != nil {
			t.Fatalf("%s is replaced by %s %s: nothing says which Wasmtime that holds", d.Path, d.Replace.Path, d.Replace.Version)
		}
		if err := check(d.Version); err != nil {
			t.Fatal(err)
		}
		return
	}
	t.Fatalf("this test binary's build info doesn't name %s", Path)
}

func TestTheOldestAllowed(t *testing.T) {
	for v, want := range map[string]bool{
		"v48.0.12": true, "v48.0.13": true, "v48.1.0": true, "v51.0.2": true, "v52.0.1": true, "v53.0.0": true, "v60.1.2": true,
		"v48.0.11": false, "v48.0.0": false, "v47.0.3": false, "v36.0.25": false, "v49.0.9": false, "v50.0.5": false, "v51.0.0": false, "v51.0.1": false, "v52.0.0": false,
		"": false, "(devel)": false, "v48": false, "v48.0.12-rc.1": false, "48.0.12": false,
	} {
		if err := check(v); (err == nil) != want {
			t.Errorf("%q: %v, want allowed %v", v, err, want)
		}
	}
}
