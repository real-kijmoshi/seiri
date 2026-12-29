package main

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"syscall"
	"time"
	"unicode"
)

type Risk string

const (
	Safe  Risk = "safe"  // rebuilds itself or is provably dead
	Check Risk = "check" // probably fine, a human should look
	Info  Risk = "info"  // nothing to do
)

// Action is something seiri can do itself AND undo (except "stop").
type Action struct {
	Kind  string   `json:"kind"` // move | project | agent | stop | app
	Path  string   `json:"path,omitempty"`
	Label string   `json:"label,omitempty"`
	Data  []string `json:"data,omitempty"` // app: folders named exactly after its bundle id
	PID   int      `json:"pid,omitempty"`
	Ident string   `json:"ident,omitempty"` // start time + command, re-checked before stopping
}

type Item struct {
	ID      string   `json:"id"`
	Name    string   `json:"name"`
	Detail  string   `json:"detail"`
	Risk    Risk     `json:"risk"`
	About   string   `json:"about,omitempty"` // what this thing is, in plain words
	Size    int64    `json:"size,omitempty"`
	Reclaim bool     `json:"reclaimable,omitempty"` // Size counts as space you can get back
	N       int64    `json:"value,omitempty"`
	Metric  string   `json:"metric,omitempty"` // right-hand column when Size is not it
	Why     string   `json:"why"`
	Facts   []string `json:"facts,omitempty"`
	Action  *Action  `json:"action,omitempty"`
	Cmd     string   `json:"command,omitempty"` // shown in full, run only after a yes to this one
}

// Selectable: seiri can act on it. A command of only comments is advice.
func (i Item) Selectable() bool {
	if i.Action != nil {
		return true
	}
	for _, l := range strings.Split(i.Cmd, "\n") {
		if l != "" && l[0] != '#' {
			return true
		}
	}
	return false
}

type Section struct {
	Key, Title, Blurb string
	Scan              func() []Item
}

// Order matters: biggest waste on a dev machine first.
var sections = []Section{
	{"spaces", "Agent workspaces", "a full checkout for every T3, Codex, Claude or Cursor task", scanSpaces},
	{"projects", "Projects", "older copies of the same project, unpushed work, build folders", scanProjects},
	{"junk", "Caches & leftovers", "things that rebuild themselves, old versions, Docker", scanJunk},
	{"apps", "Apps", "what is installed, what it is, and whether you use it", scanApps},
	{"clis", "Command-line tools", "what each is for, and whether you use it", scanCLIs},
	{"big", "Biggest folders", "where the rest of your space went", scanBig},
	{"startup", "Starts by itself", "what launches without asking you", scanStartup},
	{"procs", "Left running", "forgotten dev servers, and who uses your memory", scanProcs},
	{"speed", "Slowing you down", "measured, not guessed", scanSpeed},
}

// env -------------------------------------------------------------------------

var home = func() string { h, _ := os.UserHomeDir(); return h }()

// sysRoot lets the tests point /Applications, /Library etc. at a fixture.
var sysRoot = os.Getenv("SEIRI_ROOT")

func sys(p string) string { return sysRoot + p }
func inHome(p ...string) string {
	return filepath.Join(append([]string{home}, p...)...)
}

func tilde(p string) string {
	if p == home {
		return "~"
	}
	if strings.HasPrefix(p, home+"/") {
		return "~" + p[len(home):]
	}
	return p
}

func exists(p string) bool  { _, e := os.Stat(p); return e == nil }
func missing(p string) bool { _, e := os.Stat(p); return os.IsNotExist(e) }

func run(d time.Duration, name string, args ...string) (string, error) {
	return runEnv(d, nil, name, args...)
}

func runEnv(d time.Duration, env []string, name string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), d)
	defer cancel()
	c := exec.CommandContext(ctx, tool(name), args...)
	c.Env = append(append(os.Environ(), "LC_ALL=C"), env...)
	c.SysProcAttr = &syscall.SysProcAttr{Setsid: true} // cannot grab our terminal
	c.WaitDelay = 300 * time.Millisecond
	out, err := c.Output()
	if ctx.Err() != nil {
		return string(out), ctx.Err()
	}
	return string(out), err
}

// tool finds system commands even when the shell's PATH lacks /usr/sbin.
func tool(name string) string {
	if strings.Contains(name, "/") {
		return name
	}
	if p, err := exec.LookPath(name); err == nil {
		return p
	}
	for _, d := range []string{"/usr/sbin/", "/sbin/", "/usr/bin/", "/bin/"} {
		if exists(d + name) {
			return d + name
		}
	}
	return name
}

func quote(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }

// clean strips control characters: file names may contain escape sequences.
func clean(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) {
			return -1
		}
		return r
	}, s)
}

// disk usage ------------------------------------------------------------------

var walkSlots = make(chan struct{}, 8)

// du returns allocated bytes (so sparse files like Docker.raw are honest),
// counts hard links once and never follows symlinks.
func du(path string) int64 {
	var (
		mu    sync.Mutex
		seen  = map[[2]uint64]bool{}
		total int64
		wg    sync.WaitGroup
	)
	var dev uint64
	add := func(fi os.FileInfo) bool {
		st, ok := fi.Sys().(*syscall.Stat_t)
		if !ok || (dev != 0 && uint64(st.Dev) != dev) {
			return false // another disk is mounted here
		}
		mu.Lock()
		defer mu.Unlock()
		if !fi.IsDir() && st.Nlink > 1 {
			k := [2]uint64{uint64(st.Dev), uint64(st.Ino)}
			if seen[k] {
				return true
			}
			seen[k] = true
		}
		total += int64(st.Blocks) * 512
		return true
	}
	var walk func(string)
	walk = func(dir string) {
		es, _ := os.ReadDir(dir)
		for _, e := range es {
			fi, err := e.Info()
			if err != nil {
				continue
			}
			if !add(fi) || !e.IsDir() {
				continue
			}
			sub := filepath.Join(dir, e.Name())
			select {
			case walkSlots <- struct{}{}:
				wg.Add(1)
				go func() { defer wg.Done(); walk(sub); <-walkSlots }()
			default:
				walk(sub)
			}
		}
	}
	fi, err := os.Lstat(path)
	if err != nil {
		return 0
	}
	add(fi)
	if st, ok := fi.Sys().(*syscall.Stat_t); ok {
		dev = uint64(st.Dev)
	}
	if fi.IsDir() {
		walk(path)
	}
	wg.Wait()
	return total
}

func devOf(p string) uint64 {
	if fi, err := os.Lstat(p); err == nil {
		if st, ok := fi.Sys().(*syscall.Stat_t); ok {
			return uint64(st.Dev)
		}
	}
	return 0
}

func blocks(p string) int64 {
	if fi, err := os.Lstat(p); err == nil {
		if st, ok := fi.Sys().(*syscall.Stat_t); ok {
			return int64(st.Blocks) * 512 / max(1, int64(st.Nlink))
		}
	}
	return 0
}

func disk() (free, total int64) {
	var s syscall.Statfs_t
	if syscall.Statfs(home, &s) != nil {
		return 0, 0
	}
	return int64(s.Bavail) * int64(s.Bsize), int64(s.Blocks) * int64(s.Bsize)
}

func sortItems(items []Item) []Item {
	rank := map[Risk]int{Safe: 0, Check: 1, Info: 2}
	sort.SliceStable(items, func(a, b int) bool {
		x, y := items[a], items[b]
		if rank[x.Risk] != rank[y.Risk] {
			return rank[x.Risk] < rank[y.Risk]
		}
		return x.Size > y.Size
	})
	return items
}

// parallel runs f over n indexes, a few at a time.
func parallel(n int, f func(int)) {
	var wg sync.WaitGroup
	slots := make(chan struct{}, 6)
	for i := 0; i < n; i++ {
		wg.Add(1)
		slots <- struct{}{}
		go func(i int) { defer wg.Done(); f(i); <-slots }(i)
	}
	wg.Wait()
}
