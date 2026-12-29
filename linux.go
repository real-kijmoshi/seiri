package main

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
)

// scanPackages is the Apps group on Linux: what somebody installed on purpose,
// what it is, how big it is, and whether anything here uses it.
func scanPackages() (out []Item) {
	typed, lines := history()
	sudo := "sudo "
	if os.Geteuid() == 0 {
		sudo = ""
	}
	running := map[string]bool{}
	for _, p := range procFS("/proc") {
		for _, f := range p.paths {
			running[f] = true
		}
	}
	if s, err := run(20*time.Second, "apt-mark", "showmanual"); err == nil {
		manual := map[string]bool{}
		for _, n := range strings.Fields(s) {
			manual[n] = true
		}
		s, _ = run(20*time.Second, "dpkg-query", "-W", "-f", "${Package}\t${Installed-Size}\t${Priority}\t${Essential}\t${binary:Summary}\n")
		var its []Item
		var names []string
		for _, l := range strings.Split(s, "\n") {
			f := strings.Split(l, "\t")
			if len(f) < 5 || !manual[f[0]] || f[3] == "yes" || f[2] == "required" || f[2] == "important" || f[2] == "standard" || partOfSystem(f[0]) {
				continue
			}
			kb, _ := strconv.ParseInt(f[1], 10, 64)
			if kb < 10<<10 {
				continue
			}
			names = append(names, f[0])
			its = append(its, Item{ID: "app:apt:" + f[0], Name: f[0], Detail: f[4], About: f[4], Risk: Info, Size: kb << 10, Why: "Installed with apt."})
		}
		parallel(len(its), func(i int) {
			b, _ := run(10*time.Second, "dpkg", "-L", names[i])
			judge(&its[i], strings.Split(b, "\n"), typed, lines, running)
			if its[i].Risk == Check {
				its[i].Cmd = sudo + "apt-get remove " + quote(names[i])
			}
		})
		out = append(out, its...)
	}
	// Snap keeps the previous version of everything.
	if s, err := run(10*time.Second, "snap", "list", "--all"); err == nil {
		for _, l := range strings.Split(s, "\n") {
			f := strings.Fields(l)
			if len(f) < 6 || f[0] == "Name" {
				continue
			}
			size := du("/var/lib/snapd/snaps/" + f[0] + "_" + f[2] + ".snap")
			it := Item{ID: "app:snap:" + f[0] + f[2], Name: f[0], Detail: "snap " + f[1], Risk: Info, Size: size, Why: "Installed with snap."}
			if strings.Contains(f[len(f)-1], "disabled") {
				it.Risk, it.Reclaim, it.Detail = Check, true, "snap, old version "+f[1]
				it.Why = "The version before the current one. Snap keeps it in case an update breaks."
				it.Cmd = sudo + "snap remove " + quote(f[0]) + " --revision=" + quote(f[2])
			}
			out = append(out, it)
		}
	}
	return sortItems(out)
}

func partOfSystem(n string) bool {
	for _, p := range []string{"linux-", "ubuntu-", "debian-", "cloud-", "grub", "systemd", "initramfs", "openssh", "base-", "lib", "snapd", "sudo", "shim", "netplan", "apt", "dpkg", "ca-cert", "language-pack", "python3-", "qemu-guest", "docker", "containerd"} {
		if strings.HasPrefix(n, p) {
			return true
		}
	}
	return false
}

// judge marks a package as worth a look only with evidence: it has commands,
// nobody typed them, it runs nothing in the background, and it is big.
func judge(it *Item, files []string, typed map[string]use, lines int, running map[string]bool) {
	bins, n := 0, 0
	for _, f := range files {
		if strings.HasSuffix(f, ".service") || strings.Contains(f, "/cron.") {
			it.Facts = append(it.Facts, "runs as a service")
			return
		}
		// dpkg also lists folders like /usr, which some process always has open.
		real, err := filepath.EvalSymlinks(f)
		if fi, e := os.Stat(f); err == nil && e == nil && fi.Mode().IsRegular() && (running[f] || running[real]) {
			it.Facts = append(it.Facts, "in use right now")
			return
		}
		if d := filepath.Dir(f); d == "/usr/bin" || d == "/bin" || d == "/usr/sbin" {
			bins++
			n += typed[filepath.Base(f)].n
		}
	}
	switch {
	case n > 0:
		it.Facts = append(it.Facts, fmt.Sprintf("typed %d times", n))
	case bins > 0 && lines >= 500 && it.Size >= 100*MB:
		it.Risk, it.Reclaim = Check, true
		it.Why = "Big, not running, and none of its commands were typed. Something else may still need it, so read what apt wants to remove."
		it.Facts = append(it.Facts, fmt.Sprintf("never typed in your last %d commands", lines))
	}
}

// dockerJunk asks Docker what it could give back. No answer means no items.
func dockerJunk() (out []Item, ok bool) {
	s, err := run(20*time.Second, "docker", "system", "df", "--format", "{{.Type}}\t{{.TotalCount}}\t{{.Active}}\t{{.Size}}\t{{.Reclaimable}}")
	if err != nil {
		return nil, false
	}
	for _, l := range strings.Split(s, "\n") {
		f := strings.Split(l, "\t")
		if len(f) < 5 {
			continue
		}
		n := parseSize(strings.Fields(f[4] + " 0B")[0])
		if n < 50e6 {
			continue
		}
		it := Item{ID: "junk:docker:" + f[0], Risk: Check, Size: n, Reclaim: true, Detail: f[1] + " in total, " + f[2] + " in use"}
		switch f[0] {
		case "Images":
			it.Name, it.Why, it.Cmd = "Docker images", "Images no container uses. Docker downloads or builds them again when needed.", "docker image prune -a"
		case "Build Cache":
			it.Name, it.Why, it.Cmd = "Docker build cache", "Layers from old builds. The next build is slower once.", "docker builder prune"
		case "Containers":
			it.Name, it.Why, it.Cmd = "Stopped containers", "Files written inside containers that are not running. Look for ones you still need.", "docker ps -a --filter status=exited\ndocker container prune"
		default: // volumes hold databases
			it.Name, it.Why, it.Reclaim = "Docker volumes", "No container uses these, but volumes are where databases live. seiri only tells you.", false
			it.Risk = Info
		}
		out = append(out, it)
	}
	return out, true
}

// parseSize reads Docker's "12.3GB".
func parseSize(s string) int64 {
	n := strings.TrimRight(s, "kKMGTB")
	v, err := strconv.ParseFloat(n, 64)
	if err != nil {
		return 0
	}
	switch strings.ToUpper(s[len(n):]) {
	case "KB":
		v *= 1e3
	case "MB":
		v *= 1e6
	case "GB":
		v *= 1e9
	case "TB":
		v *= 1e12
	}
	return int64(v)
}

// oldVersions finds tools that keep every version they ever installed.
func oldVersions() (out []Item) {
	for _, t := range []struct{ glob, name, bin string }{
		{".local/share/claude/versions/*", "Claude Code", "claude"},
		{".vscode-server/cli/servers/Stable-*", "VS Code remote", ""},
		{".vscode-server/bin/*", "VS Code remote", ""},
		{".cursor-server/bin/*", "Cursor remote", ""},
		{".cursor-server/bin/linux-*/*", "Cursor remote", ""},
	} {
		m, _ := filepath.Glob(filepath.Join(globEscape(home), t.glob))
		if len(m) < 2 {
			continue
		}
		current := ""
		if t.bin != "" { // the launcher says which one is current
			current, _ = filepath.EvalSymlinks(inHome(".local", "bin", t.bin))
			if current == "" {
				continue
			}
		}
		mod := func(p string) time.Time {
			if fi, err := os.Stat(p); err == nil {
				return fi.ModTime()
			}
			return time.Time{}
		}
		sort.Slice(m, func(a, b int) bool { return mod(m[a]).After(mod(m[b])) })
		for i, p := range m {
			real, _ := filepath.EvalSymlinks(p)
			size := du(p)
			if i == 0 || real == current || within(current, real) || size < 20*MB || strings.HasPrefix(filepath.Base(p), "linux-") {
				continue
			}
			out = append(out, Item{ID: "junk:" + tilde(p), Name: t.name + ", old version", Detail: tilde(p), Risk: Safe, Size: size, Reclaim: true,
				Why: "A newer version is installed. This one is only left behind.", Facts: []string{"installed " + ago(mod(p))}, Action: &Action{Kind: "move", Path: p}})
		}
	}
	return
}
