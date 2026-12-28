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

func findRepos() (out []string) {
	var walk func(string, int)
	walk = func(d string, depth int) {
		if fi, err := os.Lstat(filepath.Join(d, ".git")); err == nil {
			if fi.IsDir() { // a .git file is a worktree or submodule
				out = append(out, d)
			}
			return
		}
		if depth == 0 {
			return
		}
		es, _ := os.ReadDir(d)
		for _, e := range es {
			n := e.Name()
			if !e.IsDir() || strings.HasPrefix(n, ".") || n == "node_modules" || strings.Contains(n, ".app") ||
				(d == home && (n == "Library" || n == "Applications" || n == "Pictures" || n == "Music" || n == "Movies")) ||
				(d == inHome("go") && n == "pkg") {
				continue
			}
			walk(filepath.Join(d, n), depth-1)
		}
	}
	walk(home, 5)
	return
}

func git(dir string, args ...string) (string, error) {
	// fsmonitor off: a repo's own config must not make us run programs.
	a := append([]string{"-c", "core.fsmonitor=false", "-C", dir}, args...)
	s, err := runEnv(15*time.Second, []string{"GIT_OPTIONAL_LOCKS=0", "GIT_TERMINAL_PROMPT=0"}, "git", a...)
	return strings.TrimSpace(s), err
}

// Folders that can be rebuilt, each only next to the file that rebuilds it.
var artifacts = []struct{ dir, proof, back string }{
	{"node_modules", "package.json", "your package manager's install"}, {".next", "package.json", "the next build"},
	{".turbo", "package.json", "the next build"}, {".expo", "package.json", "the next expo start"},
	{"target", "Cargo.toml", "cargo build"}, {"Pods", "Podfile", "pod install"},
	{"Intermediate", "*.uproject", "Unreal on the next open"}, {"DerivedDataCache", "*.uproject", "Unreal on the next open"},
}

// gitReady: on a Mac without developer tools /usr/bin/git only opens an
// installer dialog, so make sure there is a real one behind it.
func gitReady() bool {
	if tool("git") != "/usr/bin/git" || !exists("/usr/bin/xcode-select") {
		return exists(tool("git"))
	}
	_, err := run(3*time.Second, "xcode-select", "-p")
	return err == nil
}

func scanProjects() []Item {
	if !gitReady() {
		return []Item{{ID: "proj:nogit", Name: "Git is not installed", Risk: Info, Detail: "projects were not checked", Why: "seiri needs git to tell source code from build output."}}
	}
	repos := findRepos()
	rows := make([][]Item, len(repos))
	parallel(len(repos), func(i int) { rows[i] = scanRepo(repos[i]) })
	var out []Item
	parents := map[string]int{}
	for i, r := range repos {
		parents[filepath.Dir(r)]++
		out = append(out, rows[i]...)
	}
	out = sortItems(out)
	if len(parents) > 1 {
		var ps []string
		for p := range parents {
			ps = append(ps, p)
		}
		sort.Slice(ps, func(a, b int) bool {
			if parents[ps[a]] != parents[ps[b]] {
				return parents[ps[a]] > parents[ps[b]]
			}
			return ps[a] < ps[b]
		})
		it := Item{ID: "proj:spread", Name: "Scattered projects", Risk: Check, Metric: fmt.Sprintf("%d places", len(parents)),
			Detail: fmt.Sprintf("%d repos, most in %s", len(repos), tilde(ps[0])),
			Why:    "Your repos live in several folders. Each repo below has a move command. Python venvs and editor history do not survive a move."}
		for _, p := range ps[:min(len(ps), 6)] {
			it.Facts = append(it.Facts, fmt.Sprintf("%3d  %s", parents[p], tilde(p)))
		}
		out = append([]Item{it}, out...)
	}
	return out
}

func scanRepo(r string) (out []Item) {
	name := filepath.Base(r)
	var last time.Time
	if s, err := git(r, "log", "-1", "--format=%ct"); err == nil {
		n, _ := strconv.ParseInt(s, 10, 64)
		if n > 0 {
			last = time.Unix(n, 0)
		}
	}
	var flags []string
	st, err := git(r, "status", "--porcelain")
	if err != nil {
		flags = append(flags, "git status failed")
	} else if st != "" {
		flags = append(flags, fmt.Sprintf("%d uncommitted", strings.Count(st, "\n")+1))
	}
	if s, _ := git(r, "remote"); s == "" {
		flags = append(flags, "no remote, only copy")
	} else if s, _ := git(r, "rev-list", "--count", "--branches", "--not", "--remotes"); s != "" && s != "0" {
		flags = append(flags, s+" unpushed")
	}
	when := "no commits"
	if !last.IsZero() {
		when = "last commit " + ago(last)
	}
	it := Item{ID: "proj:" + tilde(r), Name: name, Risk: Info, Detail: strings.Join(append([]string{when}, flags...), " · "),
		Size: du(r), Why: "Git repository.", Facts: []string{tilde(r)}}
	if len(flags) > 0 {
		it.Why = "Has work that exists only on this Mac. Push it before you clean anything here."
	}
	dev := inHome("dev")
	if filepath.Dir(r) != dev && !strings.HasPrefix(r, dev+"/") {
		if exists(filepath.Join(dev, name)) {
			it.Facts = append(it.Facts, "~/dev/"+name+" already exists, so moving needs a new name")
		} else {
			it.Cmd = "mkdir -p " + quote(dev) + " && mv -n " + quote(r) + " " + quote(dev) + "/"
		}
	}
	out = append(out, it)

	stale := !last.IsZero() && time.Since(last) > 60*24*time.Hour
	dirs := []string{r}
	es, _ := os.ReadDir(r)
	for _, e := range es { // one level down covers most monorepos
		if e.IsDir() && !strings.HasPrefix(e.Name(), ".") && e.Name() != "node_modules" {
			dirs = append(dirs, filepath.Join(r, e.Name()))
		}
	}
	for _, d := range dirs {
		for _, a := range artifacts {
			p := filepath.Join(d, a.dir)
			fi, err := os.Lstat(p)
			proof, _ := filepath.Glob(filepath.Join(globEscape(d), a.proof))
			if err != nil || !fi.IsDir() || len(proof) == 0 {
				continue
			}
			if s, err := git(r, "--literal-pathspecs", "ls-files", "--", p); err != nil || s != "" {
				continue // tracked by git: not an artifact here
			}
			if _, err := git(r, "check-ignore", "-q", "--", p); err != nil {
				continue // not ignored either: could be source code with an unlucky name
			}
			size := du(p)
			if size < 20*MB {
				continue
			}
			rel, _ := filepath.Rel(filepath.Dir(r), p)
			x := Item{ID: "proj:" + tilde(p), Name: rel, Detail: when, Risk: Check, Size: size, Reclaim: true,
				Why: "Rebuilt by " + a.back + ". You worked here recently, so you may want it.", Facts: []string{tilde(p)}, Action: &Action{Kind: "move", Path: p}}
			if stale {
				x.Risk, x.Why = Safe, "Rebuilt by "+a.back+". The project has been quiet for months."
			}
			out = append(out, x)
		}
	}
	return
}

func globEscape(s string) string {
	return strings.NewReplacer(`\`, `\\`, `*`, `\*`, `?`, `\?`, `[`, `\[`).Replace(s)
}
