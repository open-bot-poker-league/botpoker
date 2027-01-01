package room

import (
	"maps"
	"testing"
	"testing/fstest"
)

const (
	v2Mount = "30 23 0:26 / /sys/fs/cgroup ro,nosuid shared:9 - cgroup2 cgroup rw\n"
	v1Mount = "31 23 0:27 / /sys/fs/cgroup/cpu,cpuacct rw - cgroup cgroup rw,cpu,cpuacct\n" +
		"32 23 0:28 / /sys/fs/cgroup/memory rw shared:10 - cgroup cgroup rw,memory\n"
	// 16000 KiB, and 8000 of them free.
	info = "MemTotal:       16000 kB\nMemFree:          100 kB\nMemAvailable:    8000 kB\nSwapFree: 99999 kB\n"
)

func TestLinuxMemory(t *testing.T) {
	const kib = 1 << 10
	for name, c := range map[string]struct {
		files       map[string]string
		free, total uint64 // KiB; both 0 for an error
	}{
		"no control groups": {map[string]string{}, 8000, 16000},
		"no limit": {map[string]string{"proc/self/cgroup": "0::/a\n", "proc/self/mountinfo": v2Mount,
			"sys/fs/cgroup/a/memory.max": "max\n", "sys/fs/cgroup/a/memory.high": "max\n"}, 8000, 16000},
		"a limit": {map[string]string{"proc/self/cgroup": "0::/a\n", "proc/self/mountinfo": v2Mount,
			"sys/fs/cgroup/a/memory.max": "4096000\n", "sys/fs/cgroup/a/memory.current": "1024000\n"}, 3000, 4000},
		"a container's own top has the limit": {map[string]string{"proc/self/cgroup": "0::/\n", "proc/self/mountinfo": v2Mount,
			"sys/fs/cgroup/memory.max": "4096000\n", "sys/fs/cgroup/memory.current": "1024000\n"}, 3000, 4000},
		"files it can drop are free": {map[string]string{"proc/self/cgroup": "0::/a\n", "proc/self/mountinfo": v2Mount,
			"sys/fs/cgroup/a/memory.max": "4096000\n", "sys/fs/cgroup/a/memory.current": "4096000\n",
			"sys/fs/cgroup/a/memory.stat": "anon 9\ninactive_file 1024000\nactive_file 1024000\nslab_reclaimable 512000\nslab_unreclaimable 7\n"}, 1750, 4000},
		"high is lower than max": {map[string]string{"proc/self/cgroup": "0::/a\n", "proc/self/mountinfo": v2Mount,
			"sys/fs/cgroup/a/memory.max": "4096000\n", "sys/fs/cgroup/a/memory.high": "2048000\n", "sys/fs/cgroup/a/memory.current": "1024000\n"}, 1000, 2000},
		"a group above has the least": {map[string]string{"proc/self/cgroup": "0::/a/b/c\n", "proc/self/mountinfo": v2Mount,
			"sys/fs/cgroup/a/b/c/memory.max": "4096000\n", "sys/fs/cgroup/a/b/c/memory.current": "1024\n",
			"sys/fs/cgroup/a/memory.max": "5120000\n", "sys/fs/cgroup/a/memory.current": "4096000\n"}, 1000, 4000},
		"used past its limit": {map[string]string{"proc/self/cgroup": "0::/a\n", "proc/self/mountinfo": v2Mount,
			"sys/fs/cgroup/a/memory.max": "4096000\n", "sys/fs/cgroup/a/memory.current": "5120000\n"}, 0, 4000},
		"more than there is": {map[string]string{"proc/self/cgroup": "0::/a\n", "proc/self/mountinfo": v2Mount,
			"sys/fs/cgroup/a/memory.max": "99999999999\n"}, 8000, 16000},
		"the mount starts inside": {map[string]string{"proc/self/cgroup": "0::/docker/x/a\n",
			"proc/self/mountinfo":           "30 23 0:26 /docker/x /sys/fs/my\\040cgroup ro - cgroup2 cgroup rw\n",
			"sys/fs/my cgroup/a/memory.max": "4096000\n", "sys/fs/my cgroup/a/memory.current": "1024000\n"}, 3000, 4000},
		"the mount is elsewhere": {map[string]string{"proc/self/cgroup": "0::/other\n",
			"proc/self/mountinfo":            "30 23 0:26 /docker/x /sys/fs/cgroup ro - cgroup2 cgroup rw\n",
			"sys/fs/cgroup/other/memory.max": "1024\n", "sys/fs/cgroup/other/memory.current": "0\n", // of another
			"sys/fs/cgroup/memory.max": "4096000\n", "sys/fs/cgroup/memory.current": "1024000\n"}, 3000, 4000},
		"another view comes first": {map[string]string{"proc/self/cgroup": "0::/docker/x/a\n",
			"proc/self/mountinfo":               "30 23 0:26 /other /mnt/view ro - cgroup2 cgroup rw\n" + v2Mount,
			"mnt/view/memory.max":               "1024\n", // of another
			"mnt/view/memory.current":           "0\n",
			"sys/fs/cgroup/docker/x/memory.max": "4096000\n", "sys/fs/cgroup/docker/x/memory.current": "1024000\n"}, 3000, 4000},
		"a view of its own group, and one of more": {map[string]string{"proc/self/cgroup": "0::/docker/x/a\n",
			"proc/self/mountinfo": "30 23 0:26 /docker/x/a /mnt/view ro - cgroup2 cgroup rw\n" + v2Mount,
			"mnt/view/memory.max": "8192000\n", "mnt/view/memory.current": "1024000\n",
			"sys/fs/cgroup/docker/x/a/memory.max": "8192000\n", "sys/fs/cgroup/docker/x/a/memory.current": "1024000\n",
			"sys/fs/cgroup/docker/memory.max": "4096000\n", "sys/fs/cgroup/docker/memory.current": "1024000\n"}, 3000, 4000},
		"no view shows its group: the least of them": {map[string]string{"proc/self/cgroup": "0::/x\n",
			"proc/self/mountinfo": "30 23 0:26 /a /mnt/a ro - cgroup2 cgroup rw\n31 23 0:26 /b /mnt/b ro - cgroup2 cgroup rw\n",
			"mnt/a/memory.max":    "8192000\n", "mnt/a/memory.current": "0\n",
			"mnt/b/memory.max": "4096000\n", "mnt/b/memory.current": "1024000\n"}, 3000, 4000},
		"a mount of another part lies over it": {map[string]string{"proc/self/cgroup": "0::/x\n",
			"proc/self/mountinfo":      v2Mount + "31 30 0:26 /b /sys/fs/cgroup ro - cgroup2 cgroup rw\n",
			"sys/fs/cgroup/memory.max": "4096000\n", "sys/fs/cgroup/memory.current": "1024000\n"}, 3000, 4000},
		"version 1": {map[string]string{"proc/self/cgroup": "5:cpu,cpuacct:/a\n4:memory:/a\n", "proc/self/mountinfo": v1Mount,
			"sys/fs/cgroup/memory/memory.limit_in_bytes":   "9223372036854771712\n",
			"sys/fs/cgroup/memory/a/memory.limit_in_bytes": "4096000\n", "sys/fs/cgroup/memory/a/memory.usage_in_bytes": "3072000\n",
			"sys/fs/cgroup/memory/a/memory.stat": "inactive_file 1\nactive_file 1\ntotal_inactive_file 1024000\ntotal_active_file 1024000\n"}, 2500, 4000},
		"both versions": {map[string]string{"proc/self/cgroup": "4:memory:/a\n0::/b\n", "proc/self/mountinfo": v1Mount + v2Mount,
			"sys/fs/cgroup/memory/a/memory.limit_in_bytes": "4096000\n", "sys/fs/cgroup/memory/a/memory.usage_in_bytes": "1024000\n"}, 3000, 4000},
		"a limit and no use": {map[string]string{"proc/self/cgroup": "0::/a\n", "proc/self/mountinfo": v2Mount,
			"sys/fs/cgroup/a/memory.max": "4096000\n"}, 0, 0},
		"a limit that is no number": {map[string]string{"proc/self/cgroup": "0::/a\n", "proc/self/mountinfo": v2Mount,
			"sys/fs/cgroup/a/memory.max": "4G\n"}, 0, 0},
		"no MemAvailable": {map[string]string{"proc/meminfo": "MemTotal: 16000 kB\nMemFree: 8000 kB\n"}, 0, 0},
	} {
		files := map[string]string{"proc/meminfo": info}
		maps.Copy(files, c.files)
		root := fstest.MapFS{}
		for n, s := range files {
			root[n] = &fstest.MapFile{Data: []byte(s)}
		}
		m, err := readLinux(root)
		if (err != nil) != (c.total == 0) || m != (Memory{Free: c.free * kib, Total: c.total * kib}) {
			t.Errorf("%s: %d KiB free of %d, %v; want %d of %d", name, m.Free/kib, m.Total/kib, err, c.free, c.total)
		}
	}
	if _, err := readLinux(fstest.MapFS{}); err == nil {
		t.Error("no /proc at all: no error")
	}
}
