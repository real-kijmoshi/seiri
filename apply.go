package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"syscall"
	"time"
)

// Nothing is deleted by apply. Files are renamed into ~/.seiri/held/<time>
// and a journal records each move before it happens, so undo works even after
// a crash. Only `seiri purge` deletes, and only inside ~/.seiri/held.

type entry struct {
	Kind string `json:"kind"`
	From string `json:"from"`
	To   string `json:"to"`
}

func dataDir(p ...string) string { return inHome(append([]string{".seiri"}, p...)...) }

var untouchable = []string{".ssh", ".gnupg", ".aws", ".kube", ".config", ".docker", ".seiri", ".tidy", ".Trash", ".zshrc", ".gitconfig",
	"Library/Keychains", "Library/Mail", "Library/Messages", "Library/Mobile Documents", "Library/CloudStorage", "Library/Preferences", "Library/Cookies"}

// guard is the last line of defence, independent of what any scanner said.
var errTopLevel = errors.New("protected")

// guardProject also allows ~/my-old-app, but only a folder that is a project
// itself, never one of the folders people keep things in.
func guardProject(p string) error {
	err := guard(p)
	if err != errTopLevel {
		return err
	}
	switch strings.ToLower(filepath.Base(p)) {
	case "documents", "desktop", "downloads", "pictures", "music", "movies", "videos", "public", "library", "applications", "templates", "snap", "go", "bin":
		return err
	}
	fi, e := os.Lstat(p)
	if e != nil || !fi.IsDir() || !(exists(filepath.Join(p, ".git")) || hasManifest(p)) {
		return err
	}
	return nil
}

func guard(p string) error {
	if home == "" || home == "/" || !filepath.IsAbs(p) || filepath.Clean(p) != p {
		return errors.New("bad path")
	}
	rh, err := filepath.EvalSymlinks(home)
	if err != nil {
		return err
	}
	parent, err := filepath.EvalSymlinks(filepath.Dir(p))
	if err != nil {
		return err
	}
	rel, err := filepath.Rel(rh, filepath.Join(parent, filepath.Base(p)))
	if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, "../") {
		return errors.New("outside your home folder")
	}
	low := strings.ToLower(rel) // the default macOS disk ignores case
	for _, u := range untouchable {
		u = strings.ToLower(u)
		if low == u || strings.HasPrefix(low, u+"/") || strings.HasPrefix(u, low+"/") {
			return errors.New("protected")
		}
	}
	if !strings.Contains(rel, "/") && !strings.HasPrefix(rel, ".") {
		return errTopLevel // ~/Documents, ~/Desktop, …
	}
	fi, err := os.Lstat(p)
	if err != nil {
		return err
	}
	if fi.Mode()&os.ModeSymlink != 0 {
		return errors.New("is a symlink")
	}
	return nil
}

// openFiles lists every path your processes hold open. ok is false when the
// answer is unknown, and unknown means hands off.
func openFiles() (paths []string, ok bool) {
	if sysRoot == "" && runtime.GOOS == "linux" {
		for _, p := range procFS("/proc") {
			paths = append(paths, p.paths...)
		}
		return paths, len(paths) > 0
	}
	s, _ := run(30*time.Second, "lsof", "-nP", "-u", fmt.Sprint(os.Getuid()), "-Fn")
	for _, l := range strings.Split(s, "\n") {
		if strings.HasPrefix(l, "n/") {
			paths = append(paths, l[1:])
		}
	}
	return paths, len(paths) > 0
}

func within(p, dir string) bool { return p == dir || strings.HasPrefix(p, dir+"/") }

// busy says why a folder must stay put right now, or "".
func busy(p string, open []string) string {
	real, err := filepath.EvalSymlinks(p)
	if err != nil {
		return err.Error()
	}
	for _, o := range open {
		if within(o, real) || within(o, p) {
			return "in use right now, quit the app and retry"
		}
	}
	ag, _ := filepath.Glob(filepath.Join(globEscape(inHome("Library", "LaunchAgents")), "*.plist"))
	for _, a := range ag {
		var hit bool
		var look func(any)
		look = func(v any) {
			switch v := v.(type) {
			case string:
				hit = hit || within(v, p) || within(v, real)
			case []any:
				for _, x := range v {
					look(x)
				}
			case plist:
				for _, x := range v {
					look(x)
				}
			}
		}
		look(readPlist(a))
		if hit {
			return "a startup item runs from here: " + filepath.Base(a)
		}
	}
	return ""
}

// guardApp allows exactly one thing outside your home: a whole app in the
// Applications folder that does not come from Apple.
func guardApp(p string) error {
	if filepath.Clean(p) != p || filepath.Ext(p) != ".app" {
		return errors.New("not an app")
	}
	parent, err := filepath.EvalSymlinks(filepath.Dir(p))
	if err != nil {
		return err
	}
	ok := false
	for _, d := range []string{sys("/Applications"), inHome("Applications")} {
		if r, err := filepath.EvalSymlinks(d); err == nil && within(parent, r) && !strings.Contains(parent, ".app") {
			ok = true
		}
	}
	fi, err := os.Lstat(p)
	if err != nil {
		return err
	}
	id, _ := readPlist(filepath.Join(p, "Contents", "Info.plist"))["CFBundleIdentifier"].(string)
	if !ok || !fi.IsDir() || id == "" || strings.HasPrefix(id, "com.apple.") {
		return errors.New("protected")
	}
	return nil
}

type result struct {
	Name string
	OK   bool
	Msg  string
}

func apply(items []Item) (res []result) {
	stamp := time.Now().Format("2006-01-02_15-04-05.000")
	q := dataDir("held", stamp)
	var journal []entry
	save := func() error {
		b, _ := json.MarshalIndent(journal, "", "  ")
		tmp := filepath.Join(q, "journal.tmp")
		if err := os.WriteFile(tmp, b, 0o600); err != nil {
			return err
		}
		return os.Rename(tmp, filepath.Join(q, "journal.json"))
	}
	var open []string
	known := false
	for _, it := range items {
		if it.Action != nil && it.Action.Kind != "stop" && it.Action.Kind != "agent" {
			open, known = openFiles()
			break
		}
	}
	for _, it := range items {
		if it.Action == nil {
			continue
		}
		a := it.Action
		r := result{Name: it.Name}
		switch a.Kind {
		case "stop":
			if a.PID <= 1 || a.Ident == "" || ident(a.PID) != a.Ident {
				r.Msg = "already gone"
				r.OK = true
			} else if err := syscall.Kill(a.PID, syscall.SIGTERM); err != nil {
				r.Msg = err.Error()
			} else {
				r.OK, r.Msg = true, "asked to quit"
			}
		case "move", "project", "agent", "app":
			// put moves one path, journal first.
			put := func(p string, check func(string) error) error {
				if err := check(p); err != nil {
					return err
				}
				if a.Kind != "agent" {
					if !known {
						return errors.New("could not check for open files, left alone")
					}
					if b := busy(p, open); b != "" {
						return errors.New(b)
					}
				}
				if err := os.MkdirAll(q, 0o700); err != nil {
					return err
				}
				to := filepath.Join(q, fmt.Sprintf("%03d-%s", len(journal), filepath.Base(p)))
				journal = append(journal, entry{a.Kind, p, to})
				if err := save(); err != nil {
					return err
				}
				if a.Kind == "agent" {
					run(10*time.Second, "launchctl", "bootout", fmt.Sprintf("gui/%d", os.Getuid()), p)
				}
				return os.Rename(p, to)
			}
			check := guard
			switch a.Kind {
			case "app":
				check = guardApp
			case "project":
				check = guardProject
			}
			err := put(a.Path, check)
			kept := 0
			if err == nil {
				for _, d := range a.Data {
					if put(d, guard) != nil {
						kept++
					}
				}
			}
			switch {
			case err != nil && a.Kind == "app" && errors.Is(err, os.ErrPermission):
				r.Msg = "macOS refused; drag it to the Trash in Finder"
			case err != nil:
				r.Msg = err.Error()
			default:
				r.OK, r.Msg = true, "set aside"
				if kept > 0 {
					r.Msg = fmt.Sprintf("set aside, %d data folders stayed", kept)
				}
				if a.Kind == "agent" {
					r.Msg = "turned off"
				}
			}
		}
		res = append(res, r)
	}
	return
}

func sessions() []string {
	m, _ := filepath.Glob(filepath.Join(globEscape(dataDir("held")), "*", "journal.json"))
	sort.Strings(m)
	return m
}

// undo puts the most recent session back. Anything that would overwrite a
// newer file stays in ~/.seiri/held.
func undo() ([]result, error) {
	s := sessions()
	if len(s) == 0 {
		return nil, errors.New("nothing to undo")
	}
	j := s[len(s)-1]
	b, err := os.ReadFile(j)
	if err != nil {
		return nil, err
	}
	var es []entry
	if err := json.Unmarshal(b, &es); err != nil {
		return nil, err
	}
	var res []result
	var left []entry
	for i := len(es) - 1; i >= 0; i-- {
		e := es[i]
		e.To = filepath.Join(filepath.Dir(j), filepath.Base(e.To)) // the folder may have been renamed
		r := result{Name: tilde(e.From)}
		if _, err := os.Lstat(e.To); err != nil {
			continue // never got moved
		}
		if _, err := os.Lstat(e.From); err == nil {
			r.Msg = "something new is there; old copy kept at " + tilde(e.To)
			left = append([]entry{e}, left...)
		} else if err := os.MkdirAll(filepath.Dir(e.From), 0o755); err != nil {
			r.Msg = err.Error()
			left = append([]entry{e}, left...)
		} else if err := os.Rename(e.To, e.From); err != nil {
			r.Msg = err.Error()
			left = append([]entry{e}, left...)
		} else {
			r.OK, r.Msg = true, "restored"
			if e.Kind == "agent" {
				if _, err := run(10*time.Second, "launchctl", "bootstrap", fmt.Sprintf("gui/%d", os.Getuid()), e.From); err != nil {
					r.Msg = "restored, starts at next login"
				}
			}
		}
		res = append(res, r)
	}
	if len(left) == 0 {
		os.Remove(j)
		os.Remove(filepath.Dir(j))
	} else { // set this session aside so the next undo reaches the one before
		nb, _ := json.MarshalIndent(left, "", "  ")
		os.WriteFile(filepath.Join(filepath.Dir(j), "conflicts.json"), nb, 0o600)
		os.Remove(j)
	}
	return res, nil
}

func purge() error {
	q := dataDir("held")
	fi, err := os.Lstat(q)
	if err != nil {
		return nil
	}
	if !fi.IsDir() {
		return errors.New("~/.seiri/held is not a folder")
	}
	filepath.WalkDir(q, func(p string, d os.DirEntry, err error) error {
		if d != nil && d.IsDir() {
			os.Chmod(p, 0o700) // read-only folders cannot be emptied otherwise
		}
		return nil
	})
	return os.RemoveAll(q)
}
