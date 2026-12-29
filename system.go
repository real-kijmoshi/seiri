package main

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"time"
)

// apps ------------------------------------------------------------------------

func scanApps() []Item {
	if runtime.GOOS == "linux" && sysRoot == "" {
		return scanPackages()
	}
	var paths []string
	for _, d := range []string{sys("/Applications"), inHome("Applications")} {
		for _, g := range []string{"*.app", "*/*.app"} {
			m, _ := filepath.Glob(filepath.Join(d, g))
			for _, p := range m {
				if !strings.Contains(filepath.Dir(p), ".app") {
					paths = append(paths, p)
				}
			}
		}
	}
	count := map[string]int{}
	for _, p := range paths {
		// Python 3.12/IDLE.app and Python 3.13/IDLE.app belong to different installs.
		if d := filepath.Dir(p); d == sys("/Applications") || d == inHome("Applications") {
			count[filepath.Base(p)]++
		}
	}
	casks := map[string]string{}
	for _, r := range []string{"/opt/homebrew/Caskroom/*/*/*.app", "/usr/local/Caskroom/*/*/*.app"} {
		m, _ := filepath.Glob(sys(r))
		for _, p := range m {
			casks[filepath.Base(p)] = filepath.Base(filepath.Dir(filepath.Dir(p)))
		}
	}
	out := make([]Item, len(paths))
	parallel(len(paths), func(i int) {
		p := paths[i]
		it := Item{ID: "app:" + tilde(p), Name: strings.TrimSuffix(filepath.Base(p), ".app"), Risk: Info, Size: du(p), Why: "Installed app."}
		raw, _ := run(5*time.Second, "mdls", "-name", "kMDItemLastUsedDate", "-raw", p)
		t, err := time.Parse("2006-01-02 15:04:05 -0700", strings.TrimSpace(raw))
		if err != nil {
			it.Detail = "last opened: macOS has no record"
		} else {
			it.Detail = "last opened " + ago(t)
			if time.Since(t) > 180*24*time.Hour {
				it.Risk, it.Why = Check, "You have not opened this in over six months."
			}
		}
		if count[filepath.Base(p)] > 1 {
			it.Risk, it.Why = Check, "Installed more than once. Keep the copy you actually open."
		}
		it.Facts = []string{tilde(p)}
		id, _ := readPlist(filepath.Join(p, "Contents", "Info.plist"))["CFBundleIdentifier"].(string)
		switch cask := casks[filepath.Base(p)]; {
		case id == "" || strings.HasPrefix(id, "com.apple."):
			// Apple's own apps, or one seiri cannot identify: hands off.
		case cask != "":
			it.Cmd = "brew uninstall --cask " + quote(cask)
		default:
			act := &Action{Kind: "app", Path: p, Label: id}
			if count[filepath.Base(p)] < 2 { // the other copy still needs the data
				act.Data = appData(id)
			}
			for _, d := range act.Data {
				n := du(d)
				it.Size += n
				it.Facts = append(it.Facts, "with "+tilde(d)+"  "+human(n))
			}
			it.Action, it.Reclaim = act, true
		}
		out[i] = it
	})
	return sortItems(out)
}

// appData lists folders named exactly after the bundle id. Looser matches are
// how uninstallers delete another app's files. Settings and the sandbox
// container stay: small, private to macOS, and useful if you reinstall.
func appData(id string) (out []string) {
	if strings.Count(id, ".") < 2 || strings.ContainsAny(id, "/*") {
		return nil
	}
	for _, d := range []string{"Application Support/" + id, "Caches/" + id, "HTTPStorages/" + id, "WebKit/" + id, "Logs/" + id, "Saved Application State/" + id + ".savedState"} {
		p := inHome("Library", d)
		if fi, err := os.Lstat(p); err == nil && fi.IsDir() {
			out = append(out, p)
		}
	}
	return
}

// startup ---------------------------------------------------------------------

type plist map[string]any

// parsePlist reads an XML property list. Those are plain enough that a small
// tokenizer does the job, and it keeps the binary small.
func parsePlist(data string) plist {
	next := func() (tag, text string) { // the tag, and the text before it
		i := strings.IndexByte(data, '<')
		if i < 0 {
			return "", ""
		}
		text = data[:i]
		end := ">"
		if strings.HasPrefix(data[i:], "<!--") {
			end = "-->"
		}
		j := strings.Index(data[i:], end)
		if j < 0 {
			return "", ""
		}
		tag, data = data[i+1:i+j], data[i+j+len(end):]
		return
	}
	unesc := strings.NewReplacer("&lt;", "<", "&gt;", ">", "&quot;", `"`, "&apos;", "'", "&amp;", "&")
	var value func(string, int) any
	value = func(tag string, depth int) any {
		name := strings.Fields(strings.TrimSuffix(tag, "/") + " ?")[0]
		if strings.HasSuffix(tag, "/") {
			switch name {
			case "true", "false":
				return name == "true"
			case "dict":
				return plist{}
			}
			return ""
		}
		if name != "dict" && name != "array" {
			_, text := next()
			return unesc.Replace(strings.TrimSpace(text))
		}
		m, a, key := plist{}, []any{}, ""
		for {
			t, _ := next()
			if t == "" || t[0] == '/' || depth > 50 {
				break
			}
			if t[0] == '!' {
				continue
			}
			v := value(t, depth+1)
			if t == "key" {
				key, _ = v.(string)
			} else if name == "dict" {
				m[key] = v
			} else {
				a = append(a, v)
			}
		}
		if name == "dict" {
			return m
		}
		return a
	}
	for {
		t, _ := next()
		if t == "" {
			return nil
		}
		if t == "dict" || t == "dict/" {
			return value(t, 0).(plist)
		}
	}
}

func readPlist(p string) plist {
	b, err := os.ReadFile(p)
	if err != nil {
		return nil
	}
	s := string(b)
	if strings.HasPrefix(s, "bplist") {
		s, _ = run(5*time.Second, "plutil", "-convert", "xml1", "-o", "-", p)
	}
	return parsePlist(s)
}

var interpreters = map[string]bool{"sh": true, "bash": true, "zsh": true, "python": true, "python3": true, "node": true, "ruby": true, "perl": true, "env": true, "open": true, "osascript": true}

// target returns the file a launch entry really depends on.
func target(p plist) string {
	prog, _ := p["Program"].(string)
	args, _ := p["ProgramArguments"].([]any)
	if prog == "" && len(args) > 0 {
		prog, _ = args[0].(string)
	}
	if interpreters[filepath.Base(prog)] && len(args) > 1 {
		if s, _ := args[1].(string); filepath.IsAbs(s) {
			return s
		}
	}
	return prog
}

func scanStartup() []Item {
	var out []Item
	for _, loc := range []struct {
		dir, kind string
		mine      bool
	}{
		{inHome("Library", "LaunchAgents"), "at your login", true},
		{sys("/Library/LaunchAgents"), "at every login", false},
		{sys("/Library/LaunchDaemons"), "at boot, as root", false},
	} {
		fs, _ := filepath.Glob(filepath.Join(loc.dir, "*.plist"))
		for _, f := range fs {
			p := readPlist(f)
			name := strings.TrimSuffix(filepath.Base(f), ".plist")
			it := Item{ID: "start:" + tilde(f), Name: name, Detail: loc.kind, Risk: Info, Why: "Starts by itself " + loc.kind + ".", Facts: []string{tilde(f)}}
			if p == nil {
				it.Why = "Could not read this entry."
				out = append(out, it)
				continue
			}
			lab, _ := p["Label"].(string)
			if lab == "" {
				lab = name
			}
			t := target(p)
			if t != "" {
				it.Facts = append(it.Facts, "runs "+tilde(t))
			}
			if a, _ := p["RunAtLoad"].(bool); a {
				it.Metric = "always"
			}
			if k, ok := p["KeepAlive"]; ok && k != false {
				it.Metric = "keeps alive"
				it.Facts = append(it.Facts, "macOS restarts it if it quits")
			}
			if n, _ := p["StartInterval"].(string); n != "" {
				if s, _ := strconv.Atoi(n); s > 0 {
					it.Metric = "every " + (time.Duration(s) * time.Second).String()
				}
			}
			orphan := filepath.IsAbs(t) && !strings.HasPrefix(t, "/Volumes/") && missing(sys(t)) && missing(t)
			low := strings.ToLower(name)
			switch {
			case orphan:
				it.Risk, it.Metric = Safe, "orphan"
				it.Why = "Points at a program that no longer exists. macOS still tries it."
			case strings.HasPrefix(name, "homebrew.mxcl."):
				svc := strings.TrimPrefix(name, "homebrew.mxcl.")
				it.Risk, it.Why = Check, "A Homebrew service you started once. It has run at every login since."
				it.Cmd = "brew services stop " + quote(svc)
			case strings.Contains(low, "update") || strings.Contains(low, "keystone"):
				it.Risk, it.Why = Check, "A background updater. Turning it off means that app stops updating itself."
			case !strings.HasPrefix(name, "com.apple."):
				it.Risk = Check
			}
			if it.Risk != Info && it.Cmd == "" {
				if loc.mine {
					it.Action = &Action{Kind: "agent", Path: f, Label: lab}
				} else {
					dom := "system"
					if strings.HasSuffix(loc.dir, "LaunchAgents") {
						dom = "gui/$(id -u)"
						it.Cmd = "launchctl bootout " + dom + "/" + quote(lab) + "\nlaunchctl disable " + dom + "/" + quote(lab)
					} else {
						it.Cmd = "sudo launchctl bootout " + dom + "/" + quote(lab) + "\nsudo launchctl disable " + dom + "/" + quote(lab)
					}
				}
			}
			out = append(out, it)
		}
	}
	if s, err := run(4*time.Second, "crontab", "-l"); err == nil {
		for _, l := range strings.Split(s, "\n") {
			if l = strings.TrimSpace(l); l != "" && l[0] != '#' {
				out = append(out, Item{ID: "start:cron:" + l, Name: "cron job", Detail: l, Risk: Check, Metric: "cron",
					Why: "Runs on a schedule from your crontab.", Cmd: "crontab -e"})
			}
		}
	}
	out = sortItems(append(out, linuxStartup()...))
	if runtime.GOOS != "darwin" {
		return out
	}
	return append(out, Item{ID: "start:settings", Name: "Login Items", Detail: "the list only System Settings can show", Risk: Info,
		Why: "Apps can also register themselves here. macOS keeps that list private, so check it by eye.",
		Cmd: "open 'x-apple.systempreferences:com.apple.LoginItems-Settings.extension'"})
}

// linuxStartup covers desktop autostart entries and your own systemd units.
func linuxStartup() (out []Item) {
	for _, g := range []string{".config/autostart/*.desktop", ".config/systemd/user/*.service"} {
		fs, _ := filepath.Glob(filepath.Join(home, g))
		for _, f := range fs {
			b, _ := os.ReadFile(f)
			prog, off := "", false
			for _, l := range strings.Split(string(b), "\n") {
				k, v, _ := strings.Cut(strings.TrimSpace(l), "=")
				if w := strings.Fields(v); len(w) > 0 && prog == "" && (k == "Exec" || k == "ExecStart") {
					prog = strings.ReplaceAll(strings.Trim(w[0], `"-@`), "%h", home)
				}
				off = off || (k == "Hidden" && v == "true")
			}
			if off {
				continue
			}
			name := filepath.Base(f)
			it := Item{ID: "start:" + tilde(f), Name: name, Detail: "at your login", Risk: Check, Why: "Starts by itself at your login.",
				Facts: []string{tilde(f), "runs " + tilde(prog)}, Cmd: "rm -i " + quote(f)}
			if strings.HasSuffix(name, ".service") {
				if s, _ := run(3*time.Second, "systemctl", "--user", "is-enabled", name); strings.TrimSpace(s) != "enabled" {
					continue
				}
				it.Cmd = "systemctl --user disable --now " + quote(name)
			}
			if filepath.IsAbs(prog) && missing(prog) {
				it.Metric, it.Why = "orphan", "Points at a program that no longer exists."
			}
			out = append(out, it)
		}
	}
	return
}

// processes -------------------------------------------------------------------

type proc struct {
	pid, ppid int
	rss       int64
	cpu       float64
	age       time.Duration
	comm      string
}

func listProcs() []proc {
	s, _ := run(8*time.Second, "ps", "-axo", "pid=,ppid=,rss=,pcpu=,etime=,comm=")
	var out []proc
	for _, l := range strings.Split(s, "\n") {
		f := strings.Fields(l)
		if len(f) < 6 {
			continue
		}
		p := proc{comm: strings.Join(f[5:], " "), age: etime(f[4])}
		p.pid, _ = strconv.Atoi(f[0])
		p.ppid, _ = strconv.Atoi(f[1])
		kb, _ := strconv.ParseInt(f[2], 10, 64)
		p.rss = kb << 10
		p.cpu, _ = strconv.ParseFloat(f[3], 64)
		if p.pid != os.Getpid() && p.ppid != os.Getpid() {
			out = append(out, p)
		}
	}
	return out
}

func etime(s string) time.Duration {
	days := 0
	if a, b, ok := strings.Cut(s, "-"); ok {
		days, _ = strconv.Atoi(a)
		s = b
	}
	sec := 0
	for _, x := range strings.Split(s, ":") {
		n, _ := strconv.Atoi(x)
		sec = sec*60 + n
	}
	return time.Duration(days*86400+sec) * time.Second
}

func span(d time.Duration) string {
	switch {
	case d > 48*time.Hour:
		return fmt.Sprintf("%d days", int(d.Hours()/24))
	case d > time.Hour:
		return fmt.Sprintf("%d h", int(d.Hours()))
	}
	return fmt.Sprintf("%d min", int(d.Minutes()))
}

// ident pins a process so a recycled PID is never stopped by mistake.
func ident(pid int) string {
	s, _ := run(3*time.Second, "ps", "-o", "lstart=,comm=", "-p", strconv.Itoa(pid))
	return strings.Join(strings.Fields(s), " ")
}

func devRuntime(n string) bool {
	switch strings.TrimRight(n, "0123456789.") {
	case "node", "bun", "deno", "python", "Python", "ruby", "php", "java", "next-server", "vite", "esbuild", "webpack", "cargo", "air", "uvicorn", "gunicorn":
		return true
	}
	return false
}

// lsofFields parses `lsof -F pn` output into pid → names.
func lsofFields(s string) map[int][]string {
	m, pid := map[int][]string{}, 0
	for _, l := range strings.Split(s, "\n") {
		if l == "" {
			continue
		}
		switch l[0] {
		case 'p':
			pid, _ = strconv.Atoi(l[1:])
		case 'n':
			m[pid] = append(m[pid], l[1:])
		}
	}
	return m
}

func scanProcs() []Item {
	ps := listProcs()
	linux := map[int]procInfo(nil)
	if runtime.GOOS == "linux" {
		linux = procFS("/proc")
	}
	portOut := ""
	if linux == nil {
		portOut, _ = run(10*time.Second, "lsof", "-nP", "-iTCP", "-sTCP:LISTEN", "-Fpn")
	}
	ports := lsofFields(portOut)
	managed := map[int]bool{}
	for pid, p := range linux {
		managed[pid] = p.service
		ports[pid] = p.ports
	}
	if s, err := run(4*time.Second, "launchctl", "list"); err == nil {
		for _, l := range strings.Split(s, "\n") {
			if f := strings.Fields(l); len(f) > 1 {
				n, _ := strconv.Atoi(f[0])
				managed[n] = true
			}
		}
	}
	pm2 := map[int]bool{}
	for _, p := range ps {
		pm2[p.pid] = strings.HasPrefix(p.comm, "PM2 ")
	}
	var out []Item
	type grp struct {
		rss int64
		cpu float64
		n   int
		app bool
	}
	groups := map[string]*grp{}
	for _, p := range ps {
		base := filepath.Base(p.comm)
		inApp := strings.Contains(p.comm, ".app/")
		name := base
		if inApp && !strings.Contains(p.comm, "/Python.app/") {
			name = filepath.Base(p.comm[:strings.Index(p.comm, ".app/")])
		} else {
			inApp = false
		}
		g := groups[name]
		if g == nil {
			g = &grp{app: inApp}
			groups[name] = g
		}
		g.rss, g.cpu, g.n = g.rss+p.rss, g.cpu+p.cpu, g.n+1

		if inApp || !devRuntime(base) || managed[p.pid] {
			continue
		}
		if pm2[p.ppid] {
			continue // kept alive by PM2 on purpose
		}
		if _, mine := linux[p.pid]; linux != nil && !mine {
			continue // another user's process
		}
		open := ports[p.pid]
		orphan := p.ppid == 1
		if !(len(open) > 0 && p.age > 3*time.Hour) && !(orphan && p.age > time.Hour) {
			continue
		}
		id := ident(p.pid)
		if id == "" {
			continue
		}
		it := Item{ID: fmt.Sprintf("proc:%d", p.pid), Name: base, Risk: Check, Size: p.rss,
			Why: "A dev process that has been running for " + span(p.age) + ".", Action: &Action{Kind: "stop", PID: p.pid, Ident: id},
			Facts: []string{fmt.Sprintf("pid %d", p.pid)}}
		if orphan {
			it.Why += " The terminal that started it is gone."
		}
		var ds []string
		for _, o := range open {
			if i := strings.LastIndex(o, ":"); i >= 0 && !strings.Contains(strings.Join(ds, " "), o[i:]) {
				ds = append(ds, o[i:])
			}
		}
		var c []string
		if linux != nil {
			c = []string{linux[p.pid].cwd}
		} else {
			cwd, _ := run(4*time.Second, "lsof", "-a", "-d", "cwd", "-p", strconv.Itoa(p.pid), "-Fpn")
			c = lsofFields(cwd)[p.pid]
		}
		if len(c) > 0 {
			ds = append(ds, tilde(c[0]))
		}
		it.Detail = strings.Join(append(ds, "up "+span(p.age)), "  ")
		out = append(out, it)
	}
	out = sortItems(out)
	var gs []Item
	for n, g := range groups {
		if g.rss < 100*MB {
			continue
		}
		it := Item{ID: "proc:group:" + n, Name: n, Risk: Info, Size: g.rss, Detail: fmt.Sprintf("%d process%s  %.0f%% cpu", g.n, map[bool]string{true: "", false: "es"}[g.n == 1], g.cpu),
			Why: "Memory is summed over all its processes. Shared memory is counted more than once, so read it as a ranking."}
		if g.app {
			it.Cmd = "osascript -e " + quote(`quit app "`+strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(n)+`"`)
		}
		gs = append(gs, it)
	}
	sort.Slice(gs, func(a, b int) bool { return gs[a].Size > gs[b].Size })
	return append(out, gs[:min(len(gs), 25)]...)
}

// speed -----------------------------------------------------------------------

func scanSpeed() []Item {
	var out []Item
	add := func(id, name, detail, metric string, bad bool, why, cmd string, facts ...string) {
		r := Info
		if bad {
			r = Check
		}
		out = append(out, Item{ID: "speed:" + id, Name: name, Detail: detail, Metric: metric, Risk: r, Why: why, Cmd: cmd, Facts: facts})
	}
	if free, total := disk(); total > 0 {
		pct := int(free * 100 / total)
		why := "Enough room for swap, updates and builds."
		if pct < 12 {
			why = "macOS needs free space for swap and updates. This low, everything can stutter. Start with Junk."
		}
		add("disk", "Free disk", human(free)+" of "+human(total), fmt.Sprintf("%d%%", pct), pct < 12, why, "")
	}
	if s, err := run(3*time.Second, "sysctl", "-n", "vm.swapusage"); err == nil {
		if v := numAfter(s, "used = "); v >= 0 {
			why := "Little or no swapping, so memory is not your bottleneck."
			if v > 4096 {
				why = "Memory is overflowing to disk. Closing the top apps in Running helps more than any cleaner."
			}
			add("swap", "Swap in use", "memory pushed out to disk", human(int64(v*MB)), v > 4096, why, "")
		}
	}
	if up := uptime(); up > 0 {
		{
			why := "Recently restarted."
			if up > 14*24*time.Hour {
				why = "A restart clears swap and leaked memory. It is the cheapest speed-up there is."
			}
			add("uptime", "Since last restart", "", span(up), up > 14*24*time.Hour, why, "")
		}
	}
	if ms, ok := shellStart(); ok {
		why := "New terminal tabs open quickly."
		slow := slowShellLines()
		if ms > 400 {
			why = "You wait this long for every new tab."
			if len(slow) > 0 {
				why += " These lines are the usual causes:"
			}
		}
		add("shell", "Terminal start", "median of five starts", fmt.Sprintf("%d ms", ms), ms > 400, why, "", slow...)
		out[len(out)-1].N = ms
	}
	for _, p := range listProcs() {
		if p.cpu > 60 && p.age > 10*time.Minute {
			add(fmt.Sprintf("cpu:%d", p.pid), filepath.Base(p.comm), "up "+span(p.age), fmt.Sprintf("%.0f%% cpu", p.cpu), true,
				"Using a lot of CPU right now. If you are not waiting for it, quit it.", "", fmt.Sprintf("pid %d", p.pid), clean(p.comm))
		}
	}
	if onPath("brew") {
		add("brew", "Homebrew leftovers", "old versions and unneeded dependencies", "", false, "Removes only old versions and dependencies nothing needs any more.", "brew autoremove\nbrew cleanup")
	}
	return sortItems(out)
}

// numAfter reads the number behind a marker, or -1.
func numAfter(s, mark string) float64 {
	_, r, ok := strings.Cut(s, mark)
	if !ok {
		return -1
	}
	n := 0
	for n < len(r) && (r[n] == '.' || (r[n] >= '0' && r[n] <= '9')) {
		n++
	}
	v, err := strconv.ParseFloat(r[:n], 64)
	if err != nil {
		return -1
	}
	return v
}

func uptime() time.Duration {
	if b, err := os.ReadFile("/proc/uptime"); err == nil {
		return time.Duration(max(0, numAfter(string(b), ""))) * time.Second
	}
	s, _ := run(3*time.Second, "sysctl", "-n", "kern.boottime")
	if n := numAfter(s, "{ sec = "); n > 0 {
		return time.Since(time.Unix(int64(n), 0))
	}
	return 0
}

func slowShellLines() (out []string) {
	hints := []struct{ find, say string }{
		{"nvm.sh", "loads nvm; lazy-load it or switch to fnm"}, {"conda init", "conda init; run conda only when needed"},
		{"conda shell", "conda hook; run conda only when needed"}, {"pyenv init", "pyenv init; cache its output"},
		{"rbenv init", "rbenv init; cache its output"}, {"oh-my-zsh.sh", "oh-my-zsh; trim the plugin list"},
		{"brew --prefix", "calls brew at every start; hard-code the path"},
	}
	for _, f := range []string{".zshrc", ".zprofile", ".zshenv", ".bashrc", ".bash_profile"} {
		b, _ := os.ReadFile(inHome(f))
		for i, l := range strings.Split(string(b), "\n") {
			if strings.HasPrefix(strings.TrimSpace(l), "#") {
				continue
			}
			for _, h := range hints {
				if strings.Contains(l, h.find) {
					out = append(out, fmt.Sprintf("%s:%d  %s", f, i+1, h.say))
					break
				}
			}
		}
	}
	return
}
