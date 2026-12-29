package main

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

const MB = 1 << 20

type spot struct {
	path, name string
	risk       Risk
	why, cmd   string // cmd set = seiri will not touch it itself
}

func scanJunk() []Item {
	c := func(p ...string) string { return inHome(append([]string{"Library", "Caches"}, p...)...) }
	spots := []spot{
		{inHome(".npm", "_cacache"), "npm cache", Safe, "Downloaded package tarballs. npm refills it on the next install. Installed npx tools live elsewhere and stay.", ""},
		{inHome(".bun", "install", "cache"), "Bun cache", Safe, "Bun refills it on the next install.", ""},
		{inHome(".cargo", "registry", "cache"), "Cargo crate downloads", Safe, "Cargo downloads crates again when a build needs them.", ""},
		{inHome(".gradle", "caches"), "Gradle caches", Safe, "Gradle rebuilds it. The next Android build will be slow once.", ""},
		{inHome("Library", "Developer", "Xcode", "DerivedData"), "Xcode DerivedData", Safe, "Build output and indexes. Xcode recreates it on the next build.", ""},
		{inHome("Library", "Developer", "CoreSimulator", "Caches"), "Simulator caches", Safe, "Rebuilt when a simulator boots.", ""},
		{inHome("Library", "Developer", "Xcode", "iOS DeviceSupport"), "iOS device symbols", Check, "Debug symbols for iPhones you have plugged in. Copied again on the next connect.", ""},
		{inHome("Library", "Developer", "Xcode", "Archives"), "Xcode archives", Check, "Shipped builds with their crash symbols. Keep the ones that are live in the App Store.", "open " + quote(inHome("Library", "Developer", "Xcode", "Archives"))},
		{inHome("Library", "Developer", "CoreSimulator", "Devices"), "iOS simulators", Check, "Each simulator is a full device image. The command only removes ones your Xcode can no longer run.", "xcrun simctl delete unavailable"},
		{inHome("go", "pkg", "mod"), "Go module cache", Check, "Go downloads modules again when needed.", "go clean -modcache"},
		{inHome("Library", "pnpm", "store"), "pnpm store", Check, "Shared by all pnpm projects. Prune only drops what nothing uses.", "pnpm store prune"},
		{inHome("Library", "Application Support", "MobileSync", "Backup"), "iPhone backups", Check, "May be the only copy of a phone. Manage them in Finder, never by hand.", "open -a Finder"},
		{inHome(".ollama", "models"), "Ollama models", Check, "Local AI models. List them, then remove the ones you stopped using.", "ollama list"},
	}
	taken := map[string]bool{}
	// Everything big in the two generic cache folders.
	for _, base := range []string{c(), inHome(".cache"), inHome("Library", "Logs")} {
		es, _ := os.ReadDir(base)
		for _, e := range es {
			n := e.Name()
			if !e.IsDir() || strings.HasPrefix(n, "com.apple.") || strings.HasPrefix(n, ".") || taken[filepath.Join(base, n)] {
				continue
			}
			// Unknown folders are never "safe": plenty of apps keep models,
			// browsers or plugins in a folder that is only called Caches.
			s := spot{filepath.Join(base, n), n + " cache", Check, "Kept in a cache folder, but seiri does not know this app. Look inside before clearing it.", ""}
			if filepath.Base(base) == "Logs" {
				if n == "DiagnosticReports" {
					continue // macOS needs the folder to save crash reports
				}
				s.name, s.risk, s.why = n+" logs", Safe, "Old log files. The app starts new ones."
			} else if safeCaches[n] {
				s.risk, s.why = Safe, "Downloads and build results. The tool recreates them when needed."
			} else if heavyCaches[n] {
				s.why = "Holds something you installed: browsers, AI models or environments. Clearing it means a long download."
			}
			if n == "Homebrew" {
				s.name, s.why = "Homebrew downloads", "Bottles of packages that are already installed."
			}
			spots = append(spots, s)
		}
	}
	res := make([]Item, len(spots))
	parallel(len(spots), func(i int) {
		s := spots[i]
		fi, err := os.Lstat(s.path)
		if err != nil || !fi.IsDir() {
			return
		}
		size := du(s.path)
		if size < 20*MB || (s.cmd == "" && hasSocket(s.path, 2)) {
			return
		}
		it := Item{ID: "junk:" + tilde(s.path), Name: s.name, Detail: tilde(s.path), Risk: s.risk, Size: size, Reclaim: true, Why: s.why, Cmd: s.cmd}
		if s.cmd == "" {
			it.Action = &Action{Kind: "move", Path: s.path}
		}
		res[i] = it
	})
	var out []Item
	for _, r := range res {
		if r.ID != "" {
			out = append(out, r)
		}
	}
	if runtime.GOOS == "linux" && sysRoot == "" {
		out = append(out, serverJunk()...)
	}
	if onPath("docker") {
		// Not measured: reading Docker's container raises a macOS permission prompt.
		out = append(out, Item{ID: "junk:docker", Name: "Docker", Detail: "images, containers, build cache", Metric: "ask docker", Risk: Check,
			Why: "Often the biggest single item. The prune keeps volumes, where databases live, but removes stopped containers.",
			Cmd: "docker context show   # make sure this is your local one\ndocker system df\ndocker system prune"})
	}
	out = append(out, oldInstallers()...)
	out = append(out, deadDotfolders()...)
	out = append(out, appLeftovers()...)
	return sortItems(out)
}

// serverJunk is what fills up a Linux server. It belongs to the system, so
// seiri only offers the system's own commands.
func serverJunk() (out []Item) {
	sudo := "sudo "
	if os.Geteuid() == 0 {
		sudo = ""
	}
	for _, s := range []struct{ dir, tool, name, why, cmd string }{
		{"/var/cache/apt/archives", "apt-get", "apt downloads", "Packages that are already installed. apt downloads them again if it needs to.", "apt-get clean"},
		{"/var/cache/dnf", "dnf", "dnf downloads", "Packages that are already installed. dnf downloads them again if it needs to.", "dnf clean packages"},
		{"/var/cache/pacman/pkg", "paccache", "pacman downloads", "Old package versions. The command keeps the last three of each.", "paccache -r"},
		{"/var/log/journal", "journalctl", "System log", "The journal grows for months. The command keeps the newest 200 MB.", "journalctl --vacuum-size=200M"},
	} {
		if !exists(tool(s.tool)) {
			continue
		}
		size := du(s.dir)
		if size < 20*MB || (s.tool == "journalctl" && size < 250*MB) {
			continue
		}
		out = append(out, Item{ID: "junk:" + s.dir, Name: s.name, Detail: s.dir, Risk: Check, Size: size, Reclaim: true, Why: s.why, Cmd: sudo + s.cmd})
	}
	return
}

var safeCaches = map[string]bool{"Homebrew": true, "pip": true, "Yarn": true, "go-build": true, "node-gyp": true, "typescript": true,
	"CocoaPods": true, "org.swift.swiftpm": true, "golangci-lint": true, "electron": true, "electron-builder": true}

var heavyCaches = map[string]bool{"huggingface": true, "torch": true, "whisper": true, "llama.cpp": true, "ms-playwright": true, "puppeteer": true,
	"Cypress": true, "camoufox": true, "Buzz": true, "pypoetry": true, "pnpm": true, "uv": true, "mise": true}

// hasSocket: a daemon is talking through this folder (checked two levels deep).
func hasSocket(dir string, depth int) bool {
	es, _ := os.ReadDir(dir)
	for _, e := range es {
		if e.Type()&os.ModeSocket != 0 || (e.IsDir() && depth > 0 && hasSocket(filepath.Join(dir, e.Name()), depth-1)) {
			return true
		}
	}
	return false
}

func oldInstallers() (out []Item) {
	dir := inHome("Downloads")
	es, _ := os.ReadDir(dir)
	for _, e := range es {
		switch strings.ToLower(filepath.Ext(e.Name())) {
		case ".dmg", ".pkg", ".iso", ".xip", ".deb", ".rpm":
		default:
			continue
		}
		fi, err := e.Info()
		if err != nil || !fi.Mode().IsRegular() || time.Since(fi.ModTime()) < 14*24*time.Hour {
			continue
		}
		p := filepath.Join(dir, e.Name())
		out = append(out, Item{ID: "junk:" + tilde(p), Name: e.Name(), Detail: tilde(p), Risk: Check, Size: du(p), Reclaim: true,
			Why:   "An installer you downloaded and most likely already ran.",
			Facts: []string{"downloaded " + ago(fi.ModTime())}, Action: &Action{Kind: "move", Path: p}})
	}
	return
}

// Dotfolders whose owner can be named with certainty. No credentials in here.
var dotOwners = []struct{ dir, bin, app string }{
	{".atom", "atom", "Atom"}, {".cursor", "cursor", "Cursor"}, {".windsurf", "windsurf", "Windsurf"},
	{".vscode", "code", "Visual Studio Code"}, {".lmstudio", "lms", "LM Studio"}, {".rbenv", "rbenv", ""},
	{".pyenv", "pyenv", ""}, {".minikube", "minikube", ""}, {".gradle", "gradle", "Android Studio"},
	{".android", "adb", "Android Studio"}, {".hyper_plugins", "hyper", "Hyper"}, {".oh-my-zsh", "zsh", ""},
}

func deadDotfolders() (out []Item) {
	for _, d := range dotOwners {
		p := inHome(d.dir)
		if fi, err := os.Lstat(p); err != nil || !fi.IsDir() || onPath(d.bin) || hasApp(d.app) ||
			exists(filepath.Join(p, "bin", d.bin)) {
			continue
		}
		size := du(p)
		if size < MB {
			continue
		}
		looked := "no " + d.bin + " command found"
		if d.app != "" {
			looked += fmt.Sprintf(", no %s.app either", d.app)
		}
		out = append(out, Item{ID: "junk:" + tilde(p), Name: d.dir, Detail: tilde(p), Risk: Check, Size: size, Reclaim: true,
			Why: "Settings and data of a tool that looks uninstalled.", Facts: []string{looked}, Action: &Action{Kind: "move", Path: p}})
	}
	return
}

// appLeftovers finds data folders named after a bundle id that no installed app
// or app of the same vendor uses. Always "look first": a folder name is a clue,
// not proof. App containers are skipped, reading them raises a macOS prompt.
func appLeftovers() (out []Item) {
	vendors := map[string]bool{"com.apple": true}
	vendor := func(id string) string {
		p := strings.Split(strings.ToLower(id), ".")
		if len(p) < 3 {
			return ""
		}
		return p[0] + "." + p[1]
	}
	n := 0
	for _, g := range []string{sys("/Applications/*.app"), sys("/Applications/*/*.app"), inHome("Applications", "*.app"), sys("/Library/PrivilegedHelperTools/*")} {
		m, _ := filepath.Glob(g)
		for _, a := range m {
			id, _ := readPlist(filepath.Join(a, "Contents", "Info.plist"))["CFBundleIdentifier"].(string)
			if id == "" {
				id = filepath.Base(a) // privileged helpers are named by id
				if strings.HasSuffix(a, ".app") {
					return nil // one unreadable app and "nobody uses this" is unprovable
				}
			}
			vendors[vendor(id)] = true
			n++
		}
	}
	if n == 0 {
		return nil
	}
	for _, d := range []string{"Application Support", "HTTPStorages", "WebKit", "Saved Application State"} {
		es, _ := os.ReadDir(inHome("Library", d))
		for _, e := range es {
			v := vendor(e.Name())
			if !e.IsDir() || v == "" || vendors[v] || !strings.Contains(" com org net io de app dev me co ", " "+strings.Split(v, ".")[0]+" ") {
				continue
			}
			p := inHome("Library", d, e.Name())
			size, last := du(p), newest(p)
			if size < MB || time.Since(last) < 90*24*time.Hour {
				continue
			}
			out = append(out, Item{ID: "junk:" + tilde(p), Name: strings.TrimSuffix(e.Name(), ".savedState"), Detail: tilde(p), Risk: Check, Size: size, Reclaim: true,
				Why:   "Looks like data of an app you removed. It may hold documents or settings, so look before you clear it.",
				Facts: []string{"no installed app from " + v, "last written " + ago(last)}, Action: &Action{Kind: "move", Path: p}})
		}
	}
	return
}

func newest(dir string) (t time.Time) {
	filepath.WalkDir(dir, func(_ string, d os.DirEntry, err error) error {
		if err != nil {
			t = time.Now() // cannot tell, so treat it as fresh
			return nil
		}
		if fi, e := d.Info(); e == nil && fi.ModTime().After(t) {
			t = fi.ModTime()
		}
		return nil
	})
	return
}

func hasApp(name string) bool {
	return name != "" && (exists(sys("/Applications/"+name+".app")) || exists(inHome("Applications", name+".app")))
}

func ago(t time.Time) string {
	d := int(time.Since(t).Hours() / 24)
	switch {
	case d < 1:
		return "today"
	case d == 1:
		return "yesterday"
	case d < 60:
		return fmt.Sprintf("%d days ago", d)
	case d < 730:
		return fmt.Sprintf("%d months ago", d/30)
	}
	return fmt.Sprintf("%d years ago", d/365)
}
