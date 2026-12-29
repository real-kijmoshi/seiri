package main

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// Linux tells us about open files, ports and folders in /proc, so seiri does
// not need lsof there: many distributions do not install it.

type procInfo struct {
	pid     int
	paths   []string // everything open, running from, or loaded
	cwd     string
	ports   []string // ":5173"
	service bool     // looked after by systemd
}

// lookedAfter: systemd services and containers are not forgotten dev servers.
func lookedAfter(cgroup string) bool {
	for _, s := range []string{"docker", "containerd", "kubepods", "libpod", "lxc"} {
		if strings.Contains(cgroup, s) {
			return true
		}
	}
	return strings.HasSuffix(strings.TrimSpace(cgroup), ".service")
}

// procFS reads your own processes. nil means there is no usable /proc.
func procFS(root string) map[int]procInfo {
	listen := map[string]string{} // socket inode → ":port"
	for _, f := range []string{"net/tcp", "net/tcp6"} {
		b, _ := os.ReadFile(filepath.Join(root, f))
		for _, l := range strings.Split(string(b), "\n") {
			c := strings.Fields(l)
			if len(c) < 10 || c[3] != "0A" { // 0A is LISTEN
				continue
			}
			if n, err := strconv.ParseInt(c[1][strings.LastIndex(c[1], ":")+1:], 16, 32); err == nil {
				listen["socket:["+c[9]+"]"] = ":" + strconv.FormatInt(n, 10)
			}
		}
	}
	out := map[int]procInfo{}
	es, _ := os.ReadDir(root)
	for _, e := range es {
		pid, err := strconv.Atoi(e.Name())
		if err != nil {
			continue
		}
		d := filepath.Join(root, e.Name())
		fds, err := os.ReadDir(filepath.Join(d, "fd"))
		if err != nil {
			continue // someone else's process
		}
		p := procInfo{pid: pid}
		add := func(s string) {
			if s = strings.TrimSuffix(s, " (deleted)"); filepath.IsAbs(s) {
				p.paths = append(p.paths, s)
			}
		}
		p.cwd, _ = os.Readlink(filepath.Join(d, "cwd"))
		add(p.cwd)
		exe, _ := os.Readlink(filepath.Join(d, "exe"))
		add(exe)
		for _, f := range fds {
			t, _ := os.Readlink(filepath.Join(d, "fd", f.Name()))
			add(t)
			if port := listen[t]; port != "" {
				p.ports = append(p.ports, port)
			}
		}
		maps, _ := os.ReadFile(filepath.Join(d, "maps"))
		last := ""
		for _, l := range strings.Split(string(maps), "\n") {
			if i := strings.IndexByte(l, '/'); i > 0 && l[i:] != last {
				last = l[i:]
				add(last)
			}
		}
		cg, _ := os.ReadFile(filepath.Join(d, "cgroup"))
		p.service = lookedAfter(string(cg))
		out[pid] = p
	}
	if len(out) == 0 {
		return nil
	}
	return out
}
