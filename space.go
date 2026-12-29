package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"time"
)

// Where coding agents put a full checkout for every task.
var agentRoots = []struct{ dir, name, tip string }{
	{".t3/worktrees", "T3 Code", "T3 can do this by itself: Settings, Worktrees, Cleanup. It is off by default."},
	{".codex/worktrees", "Codex", ""},
	{".cursor/worktrees", "Cursor", ""},
	{".grok/worktrees", "Grok Build", ""},
	{"conductor/workspaces", "Conductor", ""},
}

// Folders that a tool can make again. Anything else git ignores (a .env, a
// local database) exists only once and is never called safe.
var rebuildable = map[string]bool{"node_modules": true, ".next": true, ".nuxt": true, ".turbo": true, ".expo": true, ".vite": true, ".cache": true, ".parcel-cache": true,
	".svelte-kit": true, ".astro": true, ".output": true, "dist": true, "build": true, "out": true, "target": true, "coverage": true, "__pycache__": true, ".venv": true, "venv": true,
	".pytest_cache": true, ".mypy_cache": true, ".ruff_cache": true, ".gradle": true, "Pods": true, "DerivedData": true, "Intermediate": true, "DerivedDataCache": true,
	".DS_Store": true, "next-env.d.ts": true, ".tsbuildinfo": true, "test-results": true, "playwright-report": true}

var manifests = []string{"package.json", "Cargo.toml", "go.mod", "pyproject.toml", "requirements.txt", "composer.json", "pubspec.yaml", "Gemfile", "index.html"}

// project is a folder with code in it: a git repo or not.
type project struct {
	path   string
	git    bool
	files  map[string]int64 // relative path → size, without rebuildable folders
	last   time.Time        // newest source file
	head   string
	root   string // first commit: the same in every clone and copy
	remote string
	name   string // from its manifest
}

func hasManifest(d string) bool {
	for _, m := range manifests {
		if exists(filepath.Join(d, m)) {
			return true
		}
	}
	m, _ := filepath.Glob(filepath.Join(globEscape(d), "*.uproject"))
	return len(m) > 0
}

// projectRoots: your home, and on a server also where sites usually live.
func projectRoots() []string {
	out := []string{home}
	if runtime.GOOS == "linux" && sysRoot == "" {
		for _, d := range []string{"/var/www", "/srv", "/opt"} {
			if exists(d) && !within(home, d) {
				out = append(out, d)
			}
		}
	}
	return out
}

func findProjects() (out []*project) {
	var walk func(string, int)
	walk = func(d string, depth int) {
		if d != home {
			fi, err := os.Lstat(filepath.Join(d, ".git"))
			if err == nil && !fi.IsDir() {
				return // a worktree or submodule, see workspaces
			}
			if err == nil || hasManifest(d) {
				out = append(out, &project{path: d, git: err == nil})
				return
			}
		}
		if depth == 0 {
			return
		}
		es, _ := os.ReadDir(d)
		for _, e := range es {
			n := e.Name()
			if !e.IsDir() || strings.HasPrefix(n, ".") || rebuildable[n] || strings.HasSuffix(n, ".app") ||
				(d == home && (n == "Library" || n == "Applications" || n == "Pictures" || n == "Music" || n == "Movies" || n == "snap" || n == "conductor")) ||
				(d == inHome("go") && n == "pkg") {
				continue
			}
			walk(filepath.Join(d, n), depth-1)
		}
	}
	for _, r := range projectRoots() {
		walk(r, 5)
	}
	parallel(len(out), func(i int) { out[i].read() })
	return
}

// sourceFiles lists a project's own files, and when the newest one changed.
func sourceFiles(root string) (files map[string]int64, last time.Time) {
	files = map[string]int64{}
	filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		n := d.Name()
		if p != root && (n == ".git" || rebuildable[n]) {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if !d.Type().IsRegular() {
			return nil
		}
		if len(files) >= 5000 {
			return filepath.SkipAll
		}
		if fi, err := d.Info(); err == nil {
			rel, _ := filepath.Rel(root, p)
			files[rel] = fi.Size()
			if fi.ModTime().After(last) && fi.ModTime().Before(time.Now().Add(time.Hour)) {
				last = fi.ModTime()
			}
		}
		return nil
	})
	return
}

func normRemote(s string) string {
	s = strings.ToLower(strings.TrimSuffix(strings.TrimSpace(s), ".git"))
	if i := strings.Index(s, "://"); i >= 0 {
		s = s[i+3:]
	}
	if i := strings.LastIndex(s, "@"); i >= 0 {
		s = s[i+1:]
	}
	return strings.Replace(s, ":", "/", 1)
}

func (p *project) read() {
	p.files, p.last = sourceFiles(p.path)
	if p.git {
		p.head, _ = git(p.path, "rev-parse", "HEAD")
		if len(p.head) < 40 {
			p.head = ""
		}
		if s, err := git(p.path, "rev-list", "--max-parents=0", "HEAD"); err == nil && s != "" {
			l := strings.Fields(s)
			p.root = l[len(l)-1]
		}
		s, _ := git(p.path, "config", "--get", "remote.origin.url")
		p.remote = normRemote(s)
	}
	var m struct{ Name string }
	if b, err := os.ReadFile(filepath.Join(p.path, "package.json")); err == nil {
		json.Unmarshal(b, &m)
	}
	p.name = m.Name
}

// alike compares two projects by their files: how many paths they share, and
// how many of those are also the same size.
func alike(a, b *project) (paths, same float64) {
	if len(a.files) > len(b.files) {
		a, b = b, a
	}
	if len(a.files) < 8 {
		return 0, 0 // too small to tell a copy from a template
	}
	np, ns := 0, 0
	for f, n := range a.files {
		if m, ok := b.files[f]; ok {
			np++
			if m == n {
				ns++
			}
		}
	}
	return float64(np) / float64(len(a.files)), float64(ns) / float64(len(a.files))
}

// onlyVersionDiffers: the two paths are equal except for parts like 1.27.5.
func onlyVersionDiffers(a, b string) bool {
	x, y := strings.Split(a, "/"), strings.Split(b, "/")
	if len(x) != len(y) || a == b {
		return false
	}
	version := func(s string) bool {
		s = strings.TrimLeft(s, "abcdefghijklmnopqrstuvwxyz-@")
		return strings.Contains(s, ".") && strings.Trim(s, "0123456789.") == ""
	}
	for i := range x {
		if x[i] != y[i] && !(version(x[i]) && version(y[i])) {
			return false
		}
	}
	return true
}

// sameProject says why two folders are the same project, or "".
func sameProject(a, b *project) string {
	switch {
	case onlyVersionDiffers(a.path, b.path):
		return "" // toolchains side by side, like go/1.26/src and go/1.27/src
	case a.remote != "" && a.remote == b.remote:
		return "same GitHub repo"
	case a.root != "" && a.root == b.root:
		return "same git history"
	}
	paths, same := alike(a, b)
	if same >= .5 || (paths >= .7 && a.name != "" && a.name == b.name) {
		return fmt.Sprintf("%.0f%% of the files match", max(paths, same)*100)
	}
	return ""
}

// findCopies groups folders that hold the same project and returns every one
// except the one you touched last, each with the one to keep.
func findCopies(ps []*project) map[*project]*project {
	sort.SliceStable(ps, func(a, b int) bool { return ps[a].last.After(ps[b].last) })
	out := map[*project]*project{}
	for i, p := range ps {
		for _, newer := range ps[:i] {
			if out[newer] == nil && sameProject(p, newer) != "" {
				out[p] = newer
				break
			}
		}
	}
	return out
}

func copyItem(p, keep *project, open []string) Item {
	it := Item{ID: "copy:" + tilde(p.path), Name: filepath.Base(p.path), Detail: "older copy of " + tilde(keep.path) + ", " + ago(p.last), Risk: Check, Size: du(p.path), Reclaim: true,
		Why:   "The same project as " + tilde(keep.path) + ", which you changed more recently (" + ago(keep.last) + ").",
		Facts: []string{tilde(p.path), sameProject(p, keep), "last change here " + ago(p.last)}}
	extra := 0
	for f := range p.files {
		if _, ok := keep.files[f]; !ok {
			extra++
		}
	}
	if extra > 0 {
		it.Facts = append(it.Facts, fmt.Sprintf("%d files are only in this copy", extra))
	}
	if p.git && p.head != "" {
		st, err := git(p.path, "status", "--porcelain")
		_, missing := git(keep.path, "cat-file", "-e", p.head)
		switch {
		case err == nil && st != "":
			it.Facts = append(it.Facts, fmt.Sprintf("%d uncommitted changes here", strings.Count(st, "\n")+1))
		case err == nil && missing == nil:
			it.Facts = append(it.Facts, "its latest commit is also in the newer one")
		case missing != nil:
			it.Facts = append(it.Facts, "has commits the newer one does not")
		}
	}
	if busy(p.path, open) != "" {
		it.Risk, it.Reclaim, it.Metric = Info, false, "running"
		it.Why += " Something is running from this copy right now, so it stays."
		return it
	}
	if within(p.path, home) {
		it.Action = &Action{Kind: "project", Path: p.path}
	} else {
		it.Why += " It is outside your home folder and may be a live site, so seiri only points at it."
	}
	return it
}

// workspaces ------------------------------------------------------------------

func gitDirOf(d string) string {
	b, err := os.ReadFile(filepath.Join(d, ".git"))
	s, ok := strings.CutPrefix(strings.TrimSpace(string(b)), "gitdir: ")
	if err != nil || !ok {
		return ""
	}
	if !filepath.IsAbs(s) {
		s = filepath.Join(d, s)
	}
	return s
}

// isWorktree tells a worktree from a submodule, which also has a .git file.
func isWorktree(d string) bool {
	return filepath.Base(filepath.Dir(gitDirOf(d))) == "worktrees"
}

func scanSpaces() []Item {
	if !gitReady() {
		return nil
	}
	owner, tip := map[string]string{}, map[string]string{}
	var trees, loose []string
	add := func(d, who, t string) {
		if r, err := filepath.EvalSymlinks(d); err == nil && owner[r] == "" {
			owner[r], tip[r] = who, t
			trees = append(trees, r)
		}
	}
	for _, r := range agentRoots {
		// Layouts differ (<project>/<task>, <id>/<project>), so look a few levels down.
		var walk func(string, int) bool
		walk = func(d string, depth int) (found bool) {
			if fi, err := os.Lstat(filepath.Join(d, ".git")); err == nil {
				if !fi.IsDir() {
					add(d, r.name, r.tip)
				}
				return !fi.IsDir()
			}
			if depth == 0 {
				return false
			}
			es, _ := os.ReadDir(d)
			var plain []string
			for _, e := range es {
				if e.IsDir() {
					p := filepath.Join(d, e.Name())
					if walk(p, depth-1) {
						found = true
					} else {
						plain = append(plain, p)
					}
				}
			}
			if found && depth < 3 { // folders next to real workspaces: notes, scratch, failed removals
				for _, p := range plain {
					owner[p] = r.name
				}
				loose = append(loose, plain...)
			}
			return
		}
		walk(inHome(r.dir), 3)
	}
	// Git itself knows about the rest, such as <repo>/.claude/worktrees.
	for _, p := range findProjects() {
		if !p.git {
			continue
		}
		s, _ := git(p.path, "worktree", "list", "--porcelain")
		for _, l := range strings.Split(s, "\n") {
			d, ok := strings.CutPrefix(l, "worktree ")
			if r, err := filepath.EvalSymlinks(p.path); !ok || (err == nil && d == r) || d == p.path || !exists(d) || !isWorktree(d) {
				continue
			}
			who := "git worktree"
			if strings.Contains(d, "/.claude/worktrees/") {
				who = "Claude Code"
			}
			add(d, who, "")
		}
	}
	open, _ := openFiles()
	out := make([]Item, len(trees)+len(loose))
	parallel(len(trees), func(i int) { out[i] = workspaceItem(trees[i], owner[trees[i]], tip[trees[i]], open) })
	parallel(len(loose), func(i int) {
		p := loose[i]
		_, last := sourceFiles(p)
		out[len(trees)+i] = Item{ID: "space:" + tilde(p), Name: filepath.Base(p), Detail: owner[p] + ", no git here, " + ago(last), Risk: Check, Size: du(p), Reclaim: true,
			Why: "A folder an agent left next to its workspaces, like notes or a failed cleanup. " + owner[p] + " will not remove it.", Facts: []string{tilde(p)}, Action: &Action{Kind: "project", Path: p}}
	})
	return sortItems(out)
}

func workspaceItem(d, who, tip string, open []string) Item {
	name := filepath.Base(d)
	main := filepath.Dir(filepath.Dir(filepath.Dir(gitDirOf(d)))) // <main>/.git/worktrees/<name>
	it := Item{ID: "space:" + tilde(d), Name: filepath.Base(main) + "/" + name, Risk: Check, Size: du(d), Reclaim: true, Facts: []string{tilde(d)}}
	_, last := sourceFiles(d)
	for _, f := range []string{"index", "logs/HEAD"} {
		if fi, err := os.Stat(filepath.Join(gitDirOf(d), f)); err == nil && fi.ModTime().After(last) {
			last = fi.ModTime()
		}
	}
	branch, _ := git(d, "branch", "--show-current")
	it.Detail = who + ", " + ago(last)
	if branch != "" {
		it.Detail += ", " + branch
	}
	it.Why = "A full checkout made for one task."
	if tip != "" {
		it.Facts = append(it.Facts, tip)
	}
	if busy(d, open) != "" {
		it.Risk, it.Reclaim, it.Metric = Info, false, "in use"
		it.Why += " Something is working in it right now."
		return it
	}
	if within(d, home) {
		it.Action = &Action{Kind: "project", Path: d}
	}
	st, err := git(d, "status", "--porcelain")
	if err != nil {
		it.Why += " Its main repository is gone, so git cannot say whether the work was saved."
		return it
	}
	if st != "" {
		it.Why += fmt.Sprintf(" It has %d uncommitted changes that exist only here.", strings.Count(st, "\n")+1)
		return it
	}
	// Commits survive if a branch or a remote has them. The branch stays in the main repo.
	if n, err := git(d, "rev-list", "--count", "HEAD", "--not", "--branches", "--remotes"); err != nil || n != "0" {
		it.Why += " It has commits that are on no branch and no remote."
		return it
	}
	ig, err := git(d, "ls-files", "--others", "--ignored", "--exclude-standard", "--directory")
	var only []string
	for _, l := range strings.Split(ig, "\n") {
		b := filepath.Base(strings.TrimSuffix(l, "/"))
		if l != "" && !rebuildable[b] && !strings.HasSuffix(b, ".log") && !strings.HasSuffix(b, ".tsbuildinfo") {
			only = append(only, l)
		}
	}
	if err != nil || len(only) > 0 {
		it.Why += " Everything is committed, but some files are not in git: " + strings.Join(only[:min(3, len(only))], ", ") + ". Usually a copied .env, so look first."
		return it
	}
	if time.Since(last) < 7*24*time.Hour {
		it.Why += " Everything is committed, but you used it this week."
		return it
	}
	it.Risk = Safe
	it.Why += " Everything in it is committed, and the commits stay in " + tilde(main) + "."
	return it
}

// biggest ---------------------------------------------------------------------

// What the usual big folders are, so a path means something.
var known = []struct{ path, about string }{
	{"/var/lib/docker", "Docker's images, containers and volumes"}, {"/var/lib/containerd", "Container images"}, {"/var/lib/mysql", "MySQL databases"},
	{"/var/lib/postgresql", "PostgreSQL databases"}, {"/var/lib/mongodb", "MongoDB databases"}, {"/var/lib/snapd", "Snap packages"}, {"/var/log", "System logs"},
	{"/usr", "The operating system and installed packages"}, {"/snap", "Snap packages"}, {"/boot", "Linux kernels"}, {"/var/lib/apt", "Package lists"},
	{"~/.claude", "Claude Code: chat history and settings"}, {"~/.codex", "Codex: sessions and settings"}, {"~/.t3", "T3 Code: workspaces and history"},
	{"~/.cursor-server", "Cursor's remote editor"}, {"~/.vscode-server", "VS Code's remote editor"}, {"~/.nvm", "Node versions"}, {"~/.npm", "npm's download cache"},
	{"~/.local/share/pnpm", "pnpm's shared package store"}, {"~/.cache", "Caches of all kinds"}, {"~/.rustup", "Rust toolchains"}, {"~/.cargo", "Rust tools and crates"},
	{"~/Library/Developer", "Xcode, simulators and build output"}, {"~/Library/Application Support", "Data of your apps"}, {"~/Library/Caches", "App caches"},
	{"~/Downloads", "Your downloads"}, {"~/.ollama", "Local AI models"}, {"~/.gradle", "Android build caches"}, {"~/.android", "Android emulators"},
}

// Reading these raises a permission prompt on a Mac.
var macPrivate = map[string]bool{"Containers": true, "Group Containers": true, "Mail": true, "Messages": true, "Safari": true, "Mobile Documents": true, "CloudStorage": true,
	"Calendars": true, "Reminders": true, "Photos": true, "Cookies": true, "HomeKit": true, "Suggestions": true, "Accounts": true, "Daemon Containers": true}

func scanBig() []Item {
	root := home
	if runtime.GOOS == "linux" && sysRoot == "" {
		root = "/"
	}
	sizes := treeSizes(root)
	limit := max(300*MB, sizes[root]/100)
	var out []Item
	var pick func(string) bool
	children := map[string][]string{}
	for d := range sizes {
		if d != root {
			children[filepath.Dir(d)] = append(children[filepath.Dir(d)], d)
		}
	}
	about := map[string]string{}
	for _, k := range known {
		about[strings.Replace(k.path, "~", home, 1)] = k.about
	}
	// Show the most precise folder that still explains most of its parent.
	pick = func(d string) bool {
		if sizes[d] < limit {
			return false
		}
		var in int64
		for _, c := range children[d] {
			if sizes[c] >= limit {
				in += sizes[c]
			}
		}
		if about[d] == "" || within(home, d) || d == inHome(".t3") || d == inHome(".cache") || d == inHome("Library", "Application Support") {
			if in*10 >= sizes[d]*6 || within(home, d) || d == root {
				for _, c := range children[d] {
					pick(c)
				}
				return true
			}
		}
		out = append(out, Item{ID: "big:" + tilde(d), Name: tilde(d), Detail: about[d], About: about[d], Risk: Info, Size: sizes[d],
			Why: "One of the biggest folders on this disk. seiri does not touch it from here."})
		return true
	}
	pick(root)
	sort.Slice(out, func(a, b int) bool { return out[a].Size > out[b].Size })
	return out[:min(len(out), 30)]
}

// treeSizes adds up every folder down to six levels, on one disk only.
func treeSizes(root string) map[string]int64 {
	sizes := map[string]int64{}
	dev := devOf(root)
	var walk func(string, int) int64
	walk = func(d string, depth int) int64 {
		var n int64
		es, _ := os.ReadDir(d)
		for _, e := range es {
			p := filepath.Join(d, e.Name())
			if !e.IsDir() {
				n += blocks(p)
				continue
			}
			if runtime.GOOS == "darwin" && (d == inHome("Library") && macPrivate[e.Name()] || d == home && (e.Name() == "Pictures" || e.Name() == "Music" || e.Name() == "Movies" || e.Name() == ".Trash")) {
				continue
			}
			if d == "/" && (e.Name() == "proc" || e.Name() == "sys" || e.Name() == "dev" || e.Name() == "run") || devOf(p) != dev {
				continue
			}
			if depth > 0 {
				n += walk(p, depth-1)
			} else {
				n += du(p)
			}
		}
		sizes[d] = n
		return n
	}
	walk(root, 6)
	return sizes
}
