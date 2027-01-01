package room

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"math"
	"os"
	"path"
	"strconv"
	"strings"
)

func read() (Memory, error) { return readLinux(os.DirFS("/")) }

// readLinux is MemAvailable, or what the limits of this process's control
// groups leave if that is less. In WSL it is what WSL's own machine has.
// Swap isn't counted.
func readLinux(root fs.FS) (Memory, error) {
	info, err := fs.ReadFile(root, "proc/meminfo")
	if err != nil {
		return Memory{}, err
	}
	free, ok := field(info, "MemAvailable:")
	total, ok2 := field(info, "MemTotal:")
	if !ok || !ok2 || total == 0 {
		return Memory{}, errors.New("/proc/meminfo has no MemAvailable or MemTotal")
	}
	m := Memory{Free: free << 10, Total: total << 10}
	groups, err := groupDirs(root)
	if err != nil {
		return Memory{}, err
	}
	for _, g := range groups {
		if err := g.bound(root, total<<10, &m); err != nil {
			return Memory{}, err
		}
	}
	return m, nil
}

// field is the number after name at the start of one of b's lines.
func field(b []byte, name string) (uint64, bool) {
	for l := range bytes.Lines(b) {
		if f := strings.Fields(string(l)); len(f) > 1 && f[0] == name {
			n, err := strconv.ParseUint(f[1], 10, 64)
			return n, err == nil
		}
	}
	return 0, false
}

// group is the folder of a control group that limits this process's memory.
type group struct {
	dir string
	v2  bool
}

// groupDirs are this process's memory control groups, and those they are
// in, as far up as this process can see. None, if there are none.
func groupDirs(root fs.FS) ([]group, error) {
	own, err := fs.ReadFile(root, "proc/self/cgroup")
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	mounts, err := fs.ReadFile(root, "proc/self/mountinfo")
	if err != nil {
		return nil, err
	}
	var gs []group
	for l := range strings.Lines(string(own)) { // "0::/a/b" in version 2, "4:memory:/a/b" in version 1
		f := strings.SplitN(strings.TrimSuffix(l, "\n"), ":", 3)
		if len(f) != 3 {
			continue
		}
		v2 := f[0] == "0" && f[1] == ""
		if !v2 && !has(f[1], "memory") {
			continue
		}
		all := groupMounts(mounts, v2)
		shown := false
		for _, m := range all { // each may show more of the groups it is in than another
			rel, inside := strings.CutPrefix(path.Clean(f[2])+"/", strings.TrimSuffix(m.from, "/")+"/")
			if !inside {
				continue
			}
			shown = true
			for dir := path.Join(m.at, rel); ; dir = path.Dir(dir) {
				gs = append(gs, group{strings.TrimPrefix(dir, "/"), v2})
				if dir == m.at || len(dir) <= len(m.at) {
					break
				}
			}
		}
		if !shown { // it was moved, or they show other parts: their tops are the nearest there are
			for _, m := range all {
				gs = append(gs, group{strings.TrimPrefix(m.at, "/"), v2})
			}
		}
	}
	return gs, nil
}

// groupMount is where control groups are mounted, and which of them is at the
// top there.
type groupMount struct{ at, from string }

// groupMounts are all mounts of the memory control groups. There may be
// several, such as a part of them that a container shows elsewhere.
func groupMounts(mounts []byte, v2 bool) (all []groupMount) {
	s := bufio.NewScanner(bytes.NewReader(mounts))
	for s.Scan() { // "36 35 98:0 /from /at rw,noatime master:1 - cgroup2 cgroup rw,memory"
		before, after, found := strings.Cut(s.Text(), " - ")
		b, a := strings.Fields(before), strings.Fields(after)
		if !found || len(b) < 5 || len(a) < 3 {
			continue
		}
		if v2 && a[0] == "cgroup2" || !v2 && a[0] == "cgroup" && has(a[2], "memory") {
			all = append(all, groupMount{path.Clean(unescape(b[4])), unescape(b[3])})
		}
	}
	return all
}

func has(list, name string) bool {
	for s := range strings.SplitSeq(list, ",") {
		if s == name {
			return true
		}
	}
	return false
}

// unescape is a path as mountinfo writes it, with \040 for a space.
func unescape(s string) string {
	return strings.NewReplacer(`\040`, " ", `\011`, "\t", `\012`, "\n", `\134`, `\`).Replace(s)
}

// bound lowers m to what g leaves, on a machine with all bytes in all. A
// group's use counts what the system only keeps in memory for it because
// there is room: files, and its own tables of them. Of files not used
// lately all is free, and of the rest half, as in MemAvailable, which leaves
// out half at most: some of it is in use.
func (g group) bound(root fs.FS, all uint64, m *Memory) error {
	limits, use, old, kept := []string{"memory.max", "memory.high"}, "memory.current", "inactive_file", []string{"active_file", "slab_reclaimable"}
	if !g.v2 {
		limits, use, old, kept = []string{"memory.limit_in_bytes"}, "memory.usage_in_bytes", "total_inactive_file", []string{"total_active_file"}
	}
	limit := uint64(math.MaxUint64)
	for _, name := range limits {
		b, err := fs.ReadFile(root, path.Join(g.dir, name))
		if errors.Is(err, fs.ErrNotExist) {
			continue // the topmost group has none
		}
		if err != nil {
			return err
		}
		s := strings.TrimSpace(string(b))
		if s == "max" {
			continue
		}
		n, err := strconv.ParseUint(s, 10, 64)
		if err != nil {
			return fmt.Errorf("/%s/%s: %q is no size", g.dir, name, s)
		}
		limit = min(limit, n)
	}
	if limit >= all { // version 1 writes "none" as a very large number
		return nil
	}
	b, err := fs.ReadFile(root, path.Join(g.dir, use))
	if err != nil {
		return err
	}
	used, err := strconv.ParseUint(strings.TrimSpace(string(b)), 10, 64)
	if err != nil {
		return fmt.Errorf("/%s/%s: %q is no size", g.dir, use, b)
	}
	if stat, err := fs.ReadFile(root, path.Join(g.dir, "memory.stat")); err == nil {
		n, _ := field(stat, old)
		for _, name := range kept {
			k, _ := field(stat, name)
			n += k / 2
		}
		used -= min(n, used)
	}
	m.Total = min(m.Total, limit)
	m.Free = min(m.Free, limit-min(used, limit))
	return nil
}
