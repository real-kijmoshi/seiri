package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
)

// bin is one executable found on the machine.
type bin struct {
	name, path, real string
	about            string
	src, pkg, ver    string // src: brew npm cargo pipx uv go app system manual ...
	order            int    // position in PATH, big when not on PATH
}

func (b bin) owner() string { return b.src + ":" + b.pkg }

func binDirs() []string {
	dirs := filepath.SplitList(os.Getenv("PATH"))
	onP := len(dirs)
	extra := []string{sys("/opt/homebrew/bin"), sys("/opt/homebrew/sbin"), sys("/usr/local/bin"),
		inHome(".cargo", "bin"), inHome("go", "bin"), inHome(".local", "bin"), inHome("bin"),
		inHome(".bun", "bin"), inHome(".deno", "bin"), inHome(".npm-global", "bin")}
	for _, g := range []string{sys("/Library/Frameworks/Python.framework/Versions/3*/bin"), inHome("Library", "Python", "*", "bin")} {
		m, _ := filepath.Glob(g)
		extra = append(extra, m...)
	}
	seen, out := map[string]bool{}, []string{}
	for i, d := range append(dirs, extra...) {
		if !filepath.IsAbs(d) {
			continue
		}
		r, err := filepath.EvalSymlinks(d)
		if err != nil || seen[r] {
			continue
		}
		seen[r] = true
		if i >= onP {
			d = "?" + d // not on PATH
		}
		out = append(out, d)
	}
	return out
}

func onPath(name string) bool {
	for _, d := range binDirs() {
		if exists(filepath.Join(strings.TrimPrefix(d, "?"), name)) {
			return true
		}
	}
	return false
}

func after(p, marker string) []string {
	i := strings.Index(p, marker)
	if i < 0 {
		return nil
	}
	return strings.Split(p[i+len(marker):], "/")
}

// classify works out who owns a binary from where it really lives. It never
// runs the binary, so a broken or unwanted tool cannot do anything.
func classify(b *bin) {
	p := b.real
	b.pkg = b.name
	if s := after(p, "/lib/node_modules/"); len(s) > 0 {
		b.src, b.pkg = "npm", s[0]
		if strings.HasPrefix(s[0], "@") && len(s) > 1 {
			b.pkg += "/" + s[1]
		}
		root := p[:strings.Index(p, "/lib/node_modules/")+len("/lib/node_modules/")]
		b.ver, b.about = pkgInfo(filepath.Join(root, b.pkg, "package.json"))
		if b.pkg == "npm" || b.pkg == "corepack" { // ship with node itself
			b.pkg = "node"
			b.src = nodeSource(p)
		}
		return
	}
	if s := after(p, "/node_modules/"); len(s) > 0 && s[0] != ".bin" {
		b.src, b.pkg = "node package", s[0]
		if strings.HasPrefix(s[0], "@") && len(s) > 1 {
			b.pkg += "/" + s[1]
		}
		b.ver, b.about = pkgInfo(filepath.Join(p[:strings.Index(p, "/node_modules/")], "node_modules", b.pkg, "package.json"))
		return
	}
	if s := after(p, "/Cellar/"); len(s) > 1 {
		b.src, b.pkg, b.ver = "brew", s[0], s[1]
		return
	}
	if s := after(p, "/Caskroom/"); len(s) > 1 {
		b.src, b.pkg, b.ver = "cask", s[0], s[1]
		return
	}
	if s := after(p, "/pipx/venvs/"); len(s) > 0 {
		b.src, b.pkg = "pipx", s[0]
		return
	}
	if s := after(p, "/uv/tools/"); len(s) > 0 {
		b.src, b.pkg = "uv", s[0]
		return
	}
	if s := after(p, "/.nvm/versions/node/"); len(s) > 0 {
		b.src, b.pkg, b.ver = "nvm", "node", strings.TrimPrefix(s[0], "v")
		return
	}
	if s := after(p, "/gems/bin/"); s == nil && strings.Contains(p, "/gems/") && strings.Contains(p, "/bin/") {
		b.src = "gem"
		if s := after(p, "/gems/"); len(s) > 0 && strings.Contains(p, "/exe/") {
			b.pkg = s[0]
		}
		return
	}
	for _, m := range []string{"/Python.framework/Versions/", "/PythonT.framework/Versions/"} {
		if s := after(p, m); len(s) > 0 {
			b.src, b.pkg, b.ver = "python.org", "python", s[0]
			return
		}
	}
	has := func(s string) bool { return strings.Contains(p, s) }
	switch {
	case b.name == "brew" && (has("/homebrew/") || has("/Homebrew/") || strings.HasPrefix(p, "/usr/local/bin/")):
		b.src = "system" // the package manager is not a stray tool
	case has("/Android/sdk/"):
		b.src, b.pkg = "android sdk", "android-sdk"
	case has("/.yarn/"):
		b.src, b.pkg = "yarn", "yarn"
	case has("/.cargo/bin/rustup"):
		b.src, b.pkg = "rustup", "rust"
	case has("/.cargo/bin/"):
		b.src = "cargo"
	case strings.HasPrefix(p, inHome("go", "bin")+"/"):
		b.src = "go"
	case has("/Library/Python/"):
		b.src = "pip --user"
	case has("/.pyenv/"):
		b.src, b.pkg = "pyenv", "python"
	case has("/.volta/"):
		b.src, b.pkg = "volta", "node"
	case has("/.bun/"):
		b.src = "bun"
	case has("/.deno/"):
		b.src = "deno"
	case has(".app/"):
		b.src = "app"
	default:
		for _, s := range []string{"/usr/bin/", "/bin/", "/usr/lib/", "/usr/share/", "/snap/", "/usr/games/", "/usr/sbin/", "/sbin/", "/System/", "/usr/libexec/", "/Library/Apple/", "/var/run/com.apple"} {
			if strings.HasPrefix(p, s) {
				b.src = "system"
				return
			}
		}
		b.src = "manual"
	}
}

func nodeSource(p string) string {
	switch {
	case strings.Contains(p, "/.nvm/"):
		return "nvm"
	case strings.Contains(p, "/homebrew/"), strings.Contains(p, "/Cellar/"):
		return "brew"
	}
	return "nodejs.org"
}

func pkgInfo(f string) (version, about string) {
	var v struct{ Version, Description string }
	d, err := os.ReadFile(f)
	if err != nil || json.Unmarshal(d, &v) != nil {
		return "", ""
	}
	return v.Version, v.Description
}

func findBins() []bin {
	var out []bin
	for i, d := range binDirs() {
		order := i
		if strings.HasPrefix(d, "?") {
			d, order = d[1:], i+1000
		}
		es, _ := os.ReadDir(d)
		for _, e := range es {
			p := filepath.Join(d, e.Name())
			fi, err := os.Stat(p)
			if err != nil || !fi.Mode().IsRegular() || fi.Mode()&0o111 == 0 {
				continue
			}
			real, err := filepath.EvalSymlinks(p)
			if err != nil {
				continue
			}
			b := bin{name: e.Name(), path: p, real: real, order: order}
			classify(&b)
			out = append(out, b)
		}
	}
	return out
}

// Lower is better: the copy worth keeping.
func keepRank(b bin) int {
	if b.src == "rustup" || b.src == "nvm" { // version managers beat a single copy
		return 0
	}
	for i, s := range []string{"brew", "cask", "npm", "uv", "pipx", "volta", "cargo", "go", "bun", "deno", "app"} {
		if b.src == s {
			return i + 1
		}
	}
	return 50
}

func removeCmd(b bin) string {
	switch b.src {
	case "brew":
		return "brew uninstall " + quote(b.pkg)
	case "cask":
		return "brew uninstall --cask " + quote(b.pkg)
	case "npm":
		// use the npm that owns this copy, not whichever is first on PATH
		pre := b.real[:strings.Index(b.real, "/lib/node_modules/")]
		return "npm uninstall -g --prefix " + quote(pre) + " " + quote(b.pkg)
	case "pipx":
		return "pipx uninstall " + quote(b.pkg)
	case "uv":
		return "uv tool uninstall " + quote(b.pkg)
	case "cargo":
		return "cargo uninstall --bin " + quote(b.name) + "   # check the crate name with: cargo install --list"
	case "gem":
		return "gem uninstall " + quote(b.pkg)
	case "go", "manual":
		return "rm -i " + quote(b.path)
	}
	return "# " + clean(b.path) + " belongs to " + b.src + ", remove it there"
}

func label(b bin) string {
	s := b.src
	if s == "manual" {
		s = tilde(filepath.Dir(b.path))
	}
	if b.ver != "" {
		s += " " + b.ver
	}
	return s
}

func scanCLIs() []Item {
	bins := findBins()
	describe(bins)
	typed, lines := history()
	usage := func(names ...string) string {
		n, last := 0, int64(0)
		for _, x := range names {
			n, last = n+typed[x].n, max(last, typed[x].last)
		}
		switch {
		case lines < 200:
			return "" // too little history to say anything
		case n == 0:
			return fmt.Sprintf("never typed in your last %d commands (scripts and editors may still use it)", lines)
		case last > 0:
			return fmt.Sprintf("typed %d times, last %s", n, ago(time.Unix(last, 0)))
		}
		return fmt.Sprintf("typed %d times in your last %d commands", n, lines)
	}
	byName := map[string][]bin{}
	for _, b := range bins {
		if b.src == "system" {
			continue
		}
		dup := false
		for _, x := range byName[b.name] {
			dup = dup || x.real == b.real
		}
		if !dup {
			byName[b.name] = append(byName[b.name], b)
		}
	}
	// node+npm+npx from the same two places is one problem, not three.
	type group struct {
		names  []string
		copies []bin
	}
	groups := map[string]*group{}
	names := make([]string, 0, len(byName))
	for n := range byName {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, n := range names {
		cs := byName[n]
		if len(cs) < 2 {
			continue
		}
		var ks []string
		uniq := map[string]bool{}
		for _, c := range cs {
			k := c.owner()
			if c.src == "manual" || c.src == "go" || c.src == "cargo" {
				k = c.src + ":" + filepath.Dir(c.path) // two folders with the same ten tools are one problem
			} else if c.src == "node package" {
				k += filepath.Dir(c.path)
			}
			if !uniq[k] {
				ks = append(ks, k)
			}
			uniq[k] = true
		}
		if len(ks) < 2 {
			continue
		}
		sort.Strings(ks)
		k := strings.Join(ks, "|")
		if groups[k] == nil {
			groups[k] = &group{copies: cs}
		}
		groups[k].names = append(groups[k].names, n)
	}
	var out []Item
	for _, g := range groups {
		cs := g.copies
		sort.SliceStable(cs, func(a, b int) bool { return cs[a].order < cs[b].order })
		active := cs[0]
		keep := cs[0]
		for _, c := range cs[1:] {
			if keepRank(c) < keepRank(keep) {
				keep = c
			}
		}
		it := Item{ID: "cli:dup:" + g.names[0], Name: g.names[0], Risk: Check, Metric: fmt.Sprintf("%d copies", len(cs)),
			Why: fmt.Sprintf("Installed %d times. Updating one copy does not update the one you run.", len(cs))}
		if len(g.names) > 1 {
			it.Facts = append(it.Facts, "also: "+strings.Join(g.names[1:min(len(g.names), 7)], ", "))
		}
		if s := usage(g.names...); s != "" {
			it.Facts = append(it.Facts, s)
		}
		var ls, cmds []string
		for _, c := range cs {
			if it.About == "" {
				it.About = c.about
			}
			ls = append(ls, label(c))
			mark := "  "
			if c.path == active.path {
				mark = "▸ "
			}
			it.Facts = append(it.Facts, mark+label(c)+"  "+tilde(c.path))
			if c.path != keep.path {
				cmds = append(cmds, removeCmd(c))
			}
		}
		it.Detail = "keep " + strings.Split(label(keep), " ")[0] + "  (" + strings.Join(ls, ", ") + ")"
		it.Cmd = strings.Join(cmds, "\n")
		out = append(out, it)
	}
	sort.Slice(out, func(a, b int) bool { return out[a].Name < out[b].Name })
	out = append(out, runtimes()...)

	// Then the whole inventory, one line per package.
	formula, brewed := brewNames(), map[string]bool{}
	for _, b := range bins {
		if b.src == "brew" {
			brewed[b.pkg], brewed[b.name] = true, true
		}
	}
	type pk struct {
		b    bin
		bins []string
	}
	pks := map[string]*pk{}
	for _, b := range bins {
		if b.src == "system" || b.src == "app" {
			continue
		}
		k := b.owner() + b.ver
		if pks[k] == nil {
			pks[k] = &pk{b: b}
		}
		pks[k].bins = append(pks[k].bins, b.name)
	}
	// Things you asked for, as opposed to dependencies that came along.
	asked := map[string]bool{}
	if len(brewed) > 0 {
		s, _ := runEnv(20*time.Second, []string{"HOMEBREW_NO_AUTO_UPDATE=1"}, "brew", "leaves", "--installed-on-request")
		for _, n := range strings.Fields(s) {
			asked["brew:"+filepath.Base(n)] = true
		}
		s, _ = runEnv(20*time.Second, []string{"HOMEBREW_NO_AUTO_UPDATE=1"}, "brew", "outdated", "--quiet")
		if n := len(strings.Fields(s)); n > 0 {
			out = append(out, Item{ID: "cli:outdated", Name: "Updates waiting", Risk: Check, Metric: fmt.Sprint(n), Detail: strings.Join(strings.Fields(s)[:min(n, 5)], ", "),
				Why: "Homebrew packages with a newer version, going by its last refresh.", Cmd: "brew update\nbrew upgrade"})
		}
	}
	for _, b := range bins {
		if b.src == "npm" || b.src == "pipx" || b.src == "uv" || b.src == "cargo" || b.src == "go" {
			asked[b.owner()] = true
		}
	}
	var inv, loose, idle []Item
	for k, p := range pks {
		it := Item{ID: "cli:pkg:" + k, Name: p.b.pkg, Detail: tilde(p.b.path), Risk: Info, Metric: label(p.b),
			About: p.b.about, Why: "Installed through " + p.b.src + ".", Facts: []string{tilde(p.b.path), "commands: " + strings.Join(p.bins[:min(len(p.bins), 8)], ", ")}}
		if s := usage(p.bins...); s != "" {
			it.Facts = append([]string{s}, it.Facts...)
		}
		movable := formula[p.b.pkg] && !brewed[p.b.pkg] && (p.b.src == "manual" || p.b.src == "cargo" || p.b.src == "go" || p.b.src == "pipx" || p.b.src == "uv")
		if movable {
			// Install, prove a command arrived, only then remove the old copy.
			q := quote(p.b.pkg)
			it.Cmd = "brew info " + q + " | head -4\nbrew install " + q + " && ls \"$(brew --prefix " + q + ")/bin\" | grep -q . && " + removeCmd(p.b)
			it.Facts = append(it.Facts, "Homebrew has something with this name. Read its description before you say yes.")
		}
		if p.b.name == "seiri" {
			continue
		}
		used := 0
		for _, x := range p.bins {
			used += typed[x].n
		}
		if asked[p.b.owner()] && !selfMade[p.b.name] && used == 0 && lines >= 1000 {
			it.Risk = Check
			it.Why = "You installed this yourself but have not typed it once. Editors and scripts may still call it."
			it.Cmd = removeCmd(p.b)
			idle = append(idle, it)
			continue
		}
		if p.b.src == "manual" {
			it.Metric, it.Why = "by hand", "Installed by hand or by its own installer. That is fine as long as you use it."
			if used == 0 && lines >= 1000 && !selfMade[p.b.name] {
				it.Risk = Check
				it.Why = "Installed by hand, and you have not typed it once. Services and scripts may still call it."
				if it.Cmd == "" {
					it.Cmd = removeCmd(p.b)
				}
				loose = append(loose, it)
				continue
			}
		}
		inv = append(inv, it)
	}
	for _, l := range [][]Item{idle, loose, inv} {
		sort.Slice(l, func(a, b int) bool { return l[a].Name < l[b].Name })
		out = append(out, l...)
	}
	return out
}

// Tools that update themselves or are started by an editor or app.
var selfMade = map[string]bool{"claude": true, "codex": true, "cursor": true, "cursor-agent": true, "code": true, "t3": true, "uv": true, "uvx": true, "cloudflared": true, "tailscale": true}

// describe asks Homebrew what its packages are for. npm ones say so themselves.
func describe(bins []bin) {
	want, args := map[string]string{}, []string{"desc", "--formula"}
	for _, b := range bins {
		if _, seen := want[b.pkg]; b.src == "brew" && !seen {
			want[b.pkg] = ""
			args = append(args, b.pkg)
		}
	}
	if len(want) == 0 {
		return
	}
	s, _ := runEnv(30*time.Second, []string{"HOMEBREW_NO_AUTO_UPDATE=1", "HOMEBREW_NO_COLOR=1"}, "brew", args...)
	for _, l := range strings.Split(s, "\n") {
		if n, d, ok := strings.Cut(l, ": "); ok {
			want[n] = d
		}
	}
	for i := range bins {
		if bins[i].src == "brew" {
			bins[i].about = want[bins[i].pkg]
		}
	}
}

type use struct {
	n    int
	last int64
}

// history counts command names in the shell history. Only the counts leave
// this function: history lines can hold secrets, so they are never kept,
// shown or sent anywhere.
func history() (m map[string]use, lines int) {
	m = map[string]use{}
	for _, f := range []string{".zsh_history", ".bash_history"} {
		b, _ := os.ReadFile(inHome(f))
		var when int64
		for _, l := range strings.Split(string(b), "\n") {
			if strings.HasPrefix(l, "#") { // bash timestamp
				when, _ = strconv.ParseInt(l[1:], 10, 64)
				continue
			}
			if strings.HasPrefix(l, ": ") { // zsh: ": 1700000000:0;command"
				if head, cmd, ok := strings.Cut(l[2:], ";"); ok {
					t, _, _ := strings.Cut(head, ":")
					when, _ = strconv.ParseInt(t, 10, 64)
					l = cmd
				}
			}
			if strings.TrimSpace(l) == "" {
				continue
			}
			lines++
			for _, part := range strings.FieldsFunc(l, func(r rune) bool { return r == '|' || r == ';' || r == '&' }) {
				for _, w := range strings.Fields(part) {
					if w == "sudo" || w == "time" || w == "exec" || strings.Contains(w, "=") {
						continue
					}
					w = filepath.Base(w)
					u := m[w]
					m[w] = use{u.n + 1, max(u.last, when)}
					break
				}
			}
			when = 0
		}
	}
	return
}

func brewNames() map[string]bool {
	m := map[string]bool{}
	d, _ := os.ReadFile(inHome("Library", "Caches", "Homebrew", "api", "formula_names.txt"))
	if len(d) == 0 && onPath("brew") {
		s, _ := runEnv(15*time.Second, []string{"HOMEBREW_NO_AUTO_UPDATE=1"}, "brew", "formulae")
		d = []byte(s)
	}
	for _, l := range strings.Fields(string(d)) {
		m[l] = true
	}
	return m
}

func runtimes() (out []Item) {
	for _, r := range []struct{ name, dir, rm string }{
		{"node (nvm)", inHome(".nvm", "versions", "node"), "nvm uninstall "},
		{"node (fnm)", inHome(".local", "share", "fnm", "node-versions"), "fnm uninstall "},
		{"python (pyenv)", inHome(".pyenv", "versions"), "pyenv uninstall "},
		{"ruby (rbenv)", inHome(".rbenv", "versions"), "rbenv uninstall "},
		{"rust (rustup)", inHome(".rustup", "toolchains"), "rustup toolchain uninstall "},
	} {
		es, _ := os.ReadDir(r.dir)
		var vs []string
		for _, e := range es {
			if e.IsDir() && !strings.HasPrefix(e.Name(), ".") {
				vs = append(vs, e.Name())
			}
		}
		if len(vs) < 2 {
			continue
		}
		it := Item{ID: "cli:rt:" + r.name, Name: r.name, Risk: Check, Detail: strings.Join(vs, " · "), Size: du(r.dir),
			Why: fmt.Sprintf("%d versions side by side. Global packages live inside each version, so list them before removing one.", len(vs))}
		cmd := []string{"# keep the versions your projects need, then uncomment:"}
		for _, v := range vs {
			it.Facts = append(it.Facts, v+"  "+human(du(filepath.Join(r.dir, v))))
			cmd = append(cmd, "# "+r.rm+quote(v))
		}
		it.Cmd = strings.Join(cmd, "\n")
		out = append(out, it)
	}
	return
}
