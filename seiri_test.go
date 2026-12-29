package main

import (
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"syscall"
	"testing"
	"time"
)

func put(t *testing.T, p, body string, mode os.FileMode) {
	t.Helper()
	os.MkdirAll(filepath.Dir(p), 0o755)
	if err := os.WriteFile(p, []byte(body), mode); err != nil {
		t.Fatal(err)
	}
}

func link(t *testing.T, to, at string) {
	os.MkdirAll(filepath.Dir(at), 0o755)
	if err := os.Symlink(to, at); err != nil {
		t.Fatal(err)
	}
}

var big = strings.Repeat("x", 25*MB)

// fixture builds a fake Mac with stub macOS commands.
func fixture(t *testing.T) (root string) {
	root, _ = filepath.EvalSymlinks(t.TempDir())
	oh, or := home, sysRoot
	home, sysRoot = filepath.Join(root, "Users/me"), root
	t.Cleanup(func() { home, sysRoot = oh, or })
	os.MkdirAll(home, 0o755)
	hb := root + "/opt/homebrew"
	put(t, hb+"/Cellar/ffmpeg/8.0/bin/ffmpeg", "", 0o755)
	link(t, hb+"/Cellar/ffmpeg/8.0/bin/ffmpeg", hb+"/bin/ffmpeg")
	put(t, root+"/usr/local/bin/ffmpeg", "", 0o755)
	put(t, hb+"/Cellar/node/25.1.0/bin/node", "", 0o755)
	link(t, hb+"/Cellar/node/25.1.0/bin/node", hb+"/bin/node")
	put(t, inHome(".nvm/versions/node/v22.1.0/bin/node"), "", 0o755)
	put(t, inHome(".nvm/versions/node/v18.1.0/bin/node"), "", 0o755)
	put(t, hb+"/lib/node_modules/@openai/codex/package.json", `{"version":"1.2.3"}`, 0o644)
	put(t, hb+"/lib/node_modules/@openai/codex/bin/codex.js", "", 0o755)
	link(t, hb+"/lib/node_modules/@openai/codex/bin/codex.js", hb+"/bin/codex")
	put(t, inHome(".cargo/bin/rustup"), "", 0o755)
	link(t, inHome(".cargo/bin/rustup"), inHome(".cargo/bin/cargo"))
	stub := root + "/stub"
	put(t, stub+"/launchctl", "#!/bin/sh\necho \"$@\" >> "+root+"/launchctl.log\n", 0o755)
	put(t, stub+"/lsof", "#!/bin/sh\necho n/dev/null\ncat "+root+"/open 2>/dev/null\n", 0o755)
	t.Setenv("PATH", root+"/usr/local/bin:"+inHome(".nvm/versions/node/v22.1.0/bin")+":"+hb+"/bin:"+stub+":/usr/bin:/bin")
	return
}

func find(items []Item, name string) *Item {
	for i := range items {
		if items[i].Name == name {
			return &items[i]
		}
	}
	return nil
}

func TestCLIs(t *testing.T) {
	fixture(t)
	its := scanCLIs()
	f := find(its, "ffmpeg")
	if f == nil || f.Metric != "2 copies" || !strings.HasPrefix(f.Detail, "keep brew") || !strings.Contains(f.Cmd, "/usr/local/bin/ffmpeg") {
		t.Fatalf("ffmpeg: %+v", f)
	}
	n := find(its, "node")
	if n == nil || !strings.HasPrefix(n.Detail, "keep nvm") || n.Cmd != "brew uninstall 'node'" {
		t.Fatalf("node: %+v", n)
	}
	if r := find(its, "node (nvm)"); r == nil || len(r.Facts) != 2 {
		t.Fatalf("runtimes: %+v", r)
	}
	if c := find(its, "@openai/codex"); c == nil || c.Metric != "npm 1.2.3" {
		t.Fatalf("codex: %+v", c)
	}
	if c := find(its, "cargo"); c != nil {
		t.Fatalf("rustup shims reported: %+v", c)
	}
}

const agent = `<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0"><dict>
<key>EnvironmentVariables</key><dict><key>Label</key><string>decoy</string></dict>
<key>Label</key><string>%s</string><key>ProgramArguments</key><array><string>%s</string><string>-x</string></array>
<key>RunAtLoad</key><true/><key>KeepAlive</key><false/></dict></plist>`

func TestStartupApplyUndo(t *testing.T) {
	root := fixture(t)
	dead := inHome("Library/LaunchAgents/com.old.plist")
	put(t, dead, fmt.Sprintf(agent, "com.old", "/Applications/Gone.app/x"), 0o644)
	put(t, inHome("Library/LaunchAgents/com.live.plist"), fmt.Sprintf(agent, "com.live", "/bin/ls"), 0o644)
	its := scanStartup()
	o, l := find(its, "com.old"), find(its, "com.live")
	if o == nil || o.Risk != Safe || o.Action == nil || o.Action.Label != "com.old" {
		t.Fatalf("orphan: %+v", o)
	}
	if l == nil || l.Risk != Check || l.Metric != "always" {
		t.Fatalf("live: %+v", l)
	}
	res := apply([]Item{*o})
	if !res[0].OK || exists(dead) {
		t.Fatalf("%+v", res)
	}
	if r, err := undo(); err != nil || !r[0].OK || !exists(dead) {
		t.Fatalf("%+v %v", r, err)
	}
	lg, _ := os.ReadFile(root + "/launchctl.log")
	if !strings.Contains(string(lg), "bootout gui/") || !strings.Contains(string(lg), "bootstrap gui/") {
		t.Fatalf("log %s", lg)
	}
}

func TestJunkApplyUndoConflictPurge(t *testing.T) {
	fixture(t)
	npm := inHome(".npm/_cacache")
	put(t, npm+"/a", big, 0o644)
	put(t, inHome("Library/Caches/Foo/a"), big, 0o644)
	put(t, inHome("Library/Logs/DiagnosticReports/a"), big, 0o644)
	put(t, inHome("Library/Caches/com.apple.x/a"), big, 0o644)
	put(t, inHome("Library/Caches/small/a"), "x", 0o644)
	var its []Item
	for _, i := range scanJunk() {
		if i.Name != "Docker" && !strings.HasPrefix(i.ID, "junk:/var/") { // the test machine may have them
			its = append(its, i)
		}
	}
	if len(its) != 2 || its[0].Size < 25*MB || its[0].Name != "npm cache" || its[1].Risk != Check {
		t.Fatalf("%+v", its)
	}
	if res := apply(its); !res[0].OK || !res[1].OK || exists(npm) {
		t.Fatalf("%+v", res)
	}
	put(t, npm+"/new", "n", 0o644) // npm recreated it meanwhile
	res, err := undo()
	if err != nil || len(res) != 2 || !exists(inHome("Library/Caches/Foo/a")) || !exists(npm+"/new") || exists(npm+"/a") {
		t.Fatalf("%+v %v", res, err)
	}
	if _, err := undo(); err == nil {
		t.Fatal("conflict should not block undo forever")
	}
	os.Chmod(dataDir("held"), 0o700)
	if err := purge(); err != nil || exists(dataDir("held")) || !exists(npm+"/new") {
		t.Fatal("purge", err)
	}
}

func TestInUseStays(t *testing.T) {
	root := fixture(t)
	put(t, inHome(".npm/_cacache/a"), big, 0o644)
	put(t, inHome("Library/Caches/Foo/bin/run"), big, 0o755)
	var its []Item
	for _, i := range scanJunk() {
		if i.Name != "Docker" && !strings.HasPrefix(i.ID, "junk:/var/") { // the test machine may have them
			its = append(its, i)
		}
	}
	put(t, root+"/open", "n"+inHome(".npm/_cacache/a")+"\n", 0o644)
	put(t, inHome("Library/LaunchAgents/x.plist"), fmt.Sprintf(agent, "x", inHome("Library/Caches/Foo/bin/run")), 0o644)
	res := apply(its)
	if len(res) != 2 || res[0].OK || res[1].OK || !strings.Contains(res[0].Msg, "in use") || !strings.Contains(res[1].Msg, "x.plist") {
		t.Fatalf("%+v", res)
	}
	put(t, root+"/stub/lsof", "#!/bin/sh\nexit 1\n", 0o755) // unknown must not mean idle
	if res := apply(its); res[0].OK {
		t.Fatal("moved without knowing")
	}
}

func TestMoveToBrew(t *testing.T) {
	root := fixture(t)
	put(t, root+"/usr/local/bin/deno", "", 0o755)
	put(t, inHome("bin/mytool"), "", 0o755)
	put(t, inHome("Library/Caches/Homebrew/api/formula_names.txt"), "deno\nffmpeg\nnode\n", 0o644)
	its := scanCLIs()
	d, m := find(its, "deno"), find(its, "mytool")
	if d == nil || !d.Selectable() || m == nil || m.Selectable() {
		t.Fatalf("%+v %+v", d, m)
	}
	// Run it for real against a stub brew: broken install keeps, good one removes.
	old := root + "/usr/local/bin/deno"
	run := func(brew string) {
		put(t, root+"/stub/brew", "#!/bin/sh\n"+brew, 0o755)
		os.Chmod(root+"/stub/brew", 0o755)
		c := exec.Command("bash", "-c", d.Cmd)
		c.Stdin = strings.NewReader("y\n")
		c.Run()
	}
	run("[ $1 = install ] && exit 1; exit 0\n")
	if !exists(old) {
		t.Fatal("removed after a failed install")
	}
	run("[ $1 = --prefix ] && echo " + root + "/none; exit 0\n")
	if !exists(old) {
		t.Fatal("removed without a new command")
	}
	run("[ $1 = --prefix ] && echo " + root + "/opt/homebrew; exit 0\n")
	if exists(old) {
		t.Fatal("old copy not removed")
	}
}

func TestLeftovers(t *testing.T) {
	root := fixture(t)
	info := `<plist version="1.0"><dict><key>CFBundleIdentifier</key><string>com.Live.App</string><key>x</key><data>AA</data></dict></plist>`
	put(t, root+"/Applications/Live.app/Contents/Info.plist", info, 0o644)
	old := time.Now().Add(-200 * 24 * time.Hour)
	for _, n := range []string{"com.gone.app", "com.live.helper", "com.fresh.app", "Notes"} {
		p := inHome("Library/Application Support", n, "d")
		put(t, p, big, 0o644)
		if n != "com.fresh.app" {
			os.Chtimes(p, old, old)
			os.Chtimes(filepath.Dir(p), old, old)
		}
	}
	l := appLeftovers()
	if len(l) != 1 || l[0].Name != "com.gone.app" || l[0].Risk != Check {
		t.Fatalf("%+v", l)
	}
	put(t, root+"/Applications/Odd.app/x", "", 0o644) // no readable Info.plist
	if l := appLeftovers(); l != nil {
		t.Fatalf("guessed anyway: %+v", l)
	}
}

func TestUninstall(t *testing.T) {
	root := fixture(t)
	mk := func(name, id string) string {
		p := root + "/Applications/" + name + ".app"
		put(t, p+"/Contents/Info.plist", `<plist><dict><key>CFBundleIdentifier</key><string>`+id+`</string></dict></plist>`, 0o644)
		return p
	}
	app, apple, cask := mk("Foo", "com.foo.app"), mk("Safari", "com.apple.Safari"), mk("Bar", "com.bar.app")
	link(t, cask, root+"/opt/homebrew/Caskroom/bar-app/1.0/Bar.app")
	data, other := inHome("Library/Application Support/com.foo.app"), inHome("Library/Application Support/com.foo.other")
	put(t, data+"/d", big, 0o644)
	put(t, other+"/d", big, 0o644)
	its := scanApps()
	f, s, b := find(its, "Foo"), find(its, "Safari"), find(its, "Bar")
	if f == nil || f.Action == nil || len(f.Action.Data) != 1 || f.Size < 25*MB || s.Selectable() || b.Action != nil || b.Cmd != "brew uninstall --cask 'bar-app'" {
		t.Fatalf("%+v\n%+v\n%+v", f, s, b)
	}
	put(t, root+"/open", "n"+app+"/Contents/MacOS/Foo\n", 0o644) // running
	if r := apply([]Item{*f}); r[0].OK || !exists(app) || !exists(data) {
		t.Fatalf("%+v", r)
	}
	os.Remove(root + "/open")
	if r := apply([]Item{*f}); !r[0].OK || exists(app) || exists(data) || !exists(other) {
		t.Fatalf("%+v", r)
	}
	if r, err := undo(); err != nil || len(r) != 2 || !exists(app+"/Contents/Info.plist") || !exists(data+"/d") {
		t.Fatalf("%+v %v", r, err)
	}
	link(t, app, root+"/Applications/Link.app")
	for _, p := range []string{apple, root + "/Applications", root + "/Applications/Link.app", app + "/Contents/X.app", root + "/opt/homebrew/Caskroom/bar-app/1.0/Bar.app"} {
		if guardApp(p) == nil {
			t.Error("allowed", p)
		}
	}
}

func TestIdleTools(t *testing.T) {
	root := fixture(t)
	put(t, root+"/stub/brew", "#!/bin/sh\n[ $1 = leaves ] && echo ffmpeg && echo jq\n[ $1 = outdated ] && echo jq\nexit 0\n", 0o755)
	hb := root + "/opt/homebrew"
	for _, n := range []string{"jq", "libdep"} {
		put(t, hb+"/Cellar/"+n+"/1/bin/"+n, "", 0o755)
		link(t, hb+"/Cellar/"+n+"/1/bin/"+n, hb+"/bin/"+n)
	}
	put(t, inHome(".zsh_history"), strings.Repeat("ls\n", 1200), 0o600)
	its := scanCLIs()
	if j := find(its, "jq"); j == nil || j.Risk != Check || j.Cmd != "brew uninstall 'jq'" {
		t.Fatalf("%+v", j)
	}
	if d := find(its, "libdep"); d == nil || d.Risk != Info {
		t.Fatalf("dependency offered: %+v", d)
	}
	if find(its, "Updates waiting") == nil {
		t.Fatal("no updates")
	}
	put(t, inHome(".zsh_history"), strings.Repeat("ls\n", 1200)+"jq .\n", 0o600)
	if j := find(scanCLIs(), "jq"); j.Risk != Info {
		t.Fatalf("used tool offered: %+v", j)
	}
}

func TestAdoptOldFolder(t *testing.T) {
	fixture(t)
	put(t, inHome(".tidy/quarantine/2026/000-_cacache/a"), "x", 0o644)
	put(t, inHome(".tidy/quarantine/2026/journal.json"), `[{"kind":"move","from":"`+inHome(".npm/_cacache")+`","to":"`+inHome(".tidy/quarantine/2026/000-_cacache")+`"}]`, 0o644)
	adopt()
	if r, err := undo(); err != nil || len(r) != 1 || !exists(inHome(".npm/_cacache/a")) {
		t.Fatalf("%+v %v", r, err)
	}
}

// From a real Mac, 28 Dec 2026: none of these are strays.
func TestClassifyRealPaths(t *testing.T) {
	for p, want := range map[string]string{
		"/opt/homebrew/bin/brew":                                              "system:brew",
		"/usr/local/Homebrew/bin/brew":                                        "system:brew",
		"/opt/homebrew/lib/ruby/gems/3.4.0/bin/pod":                           "gem:pod",
		"/Users/me/Library/Android/sdk/platform-tools/adb":                    "android sdk:android-sdk",
		"/Users/me/.yarn/bin/yarn.js":                                         "yarn:yarn",
		"/Library/Frameworks/Python.framework/Versions/3.12/bin/idle3.12":     "python.org:python",
		"/Library/Frameworks/PythonT.framework/Versions/3.15/bin/python3.15t": "python.org:python",
		"/opt/homebrew/Cellar/ruby/3.4.8/lib/ruby/gems/3.4.0/bin/bundle":      "brew:ruby",
		"/usr/local/aws-cli/aws":                                              "manual:aws",
	} {
		b := bin{name: filepath.Base(p), path: p, real: p}
		classify(&b)
		if b.owner() != want {
			t.Errorf("%s: %s, want %s", p, b.owner(), want)
		}
	}
}

// TestRealMac uses the real launchctl, lsof, plutil and /Applications.
// Only for throwaway machines: it needs SEIRI_REAL_MAC=1.
func TestRealMac(t *testing.T) {
	if os.Getenv("SEIRI_REAL_MAC") == "" {
		t.Skip()
	}
	sh := func(c string) string {
		o, _ := exec.Command("bash", "-c", c).CombinedOutput()
		return string(o)
	}
	const label = "xyz.kijmoshi.seiritest"
	ag := inHome("Library/LaunchAgents", label+".plist")
	put(t, ag, fmt.Sprintf(agent, label, "/bin/sleep"), 0o644)
	sh("plutil -replace ProgramArguments -json '[\"/bin/sleep\",\"600\"]' " + ag + "; plutil -convert binary1 " + ag)
	if o := sh("launchctl bootstrap gui/$(id -u) " + ag); o != "" {
		t.Fatal("bootstrap: ", o)
	}
	app := "/Applications/SeiriTest.app"
	put(t, app+"/Contents/Info.plist", `<plist version="1.0"><dict><key>CFBundleIdentifier</key><string>xyz.kijmoshi.seiri.app</string></dict></plist>`, 0o644)
	sh("plutil -convert binary1 " + app + "/Contents/Info.plist")
	data := inHome("Library/Application Support/xyz.kijmoshi.seiri.app")
	put(t, data+"/d", "x", 0o644)
	idle, busyDir := inHome("Library/Caches/seiri-idle"), inHome("Library/Caches/seiri-busy")
	put(t, idle+"/a", "x", 0o644)
	put(t, busyDir+"/a", "x", 0o644)
	hold, _ := os.Open(busyDir + "/a")
	defer hold.Close()

	var items []Item
	if a := find(scanStartup(), label); a == nil || a.Action == nil {
		t.Fatal("binary launch agent not found")
	} else {
		items = append(items, *a)
	}
	if a := find(scanApps(), "SeiriTest"); a == nil || a.Action == nil || len(a.Action.Data) != 1 {
		t.Fatalf("app: %+v", a)
	} else {
		items = append(items, *a)
	}
	for _, p := range []string{idle, busyDir} {
		items = append(items, Item{Name: p, Action: &Action{Kind: "move", Path: p}})
	}
	r := apply(items)
	t.Logf("%+v", r)
	if !r[0].OK || !r[1].OK || !r[2].OK || r[3].OK {
		t.Fatal("wrong result")
	}
	if strings.Contains(sh("launchctl list"), label) || exists(ag) || exists(app) || exists(data) || exists(idle) || !exists(busyDir) {
		t.Fatal("not set aside")
	}
	u, err := undo()
	t.Logf("%+v %v", u, err)
	if err != nil || !strings.Contains(sh("launchctl list"), label) || !exists(app) || !exists(data) || !exists(idle) {
		t.Fatal("not restored")
	}
	sh("launchctl bootout gui/$(id -u)/" + label)
	for _, p := range []string{ag, app, data, idle, busyDir} {
		os.RemoveAll(p)
	}
}

// TestRealLinux cleans and undoes with the real /proc and no lsof in reach.
func TestRealLinux(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip()
	}
	oh, or := home, sysRoot
	home, sysRoot = t.TempDir(), ""
	defer func() { home, sysRoot = oh, or }()
	t.Setenv("PATH", t.TempDir())
	idle, busyDir, cwd := inHome(".npm/_cacache"), inHome(".cache/pip"), inHome(".cache/go-build")
	for _, d := range []string{idle, busyDir, cwd} {
		put(t, d+"/a", big, 0o644)
	}
	f, _ := os.Open(busyDir + "/a")
	defer f.Close()
	c := exec.Command("/bin/sleep", "60")
	c.Dir = cwd
	if err := c.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { c.Process.Kill(); c.Wait() }()
	var its []Item
	for _, i := range scanJunk() {
		if i.Action != nil && strings.HasPrefix(i.Action.Path, home) {
			its = append(its, i)
		}
	}
	if len(its) != 3 {
		t.Fatalf("%+v", its)
	}
	for _, r := range apply(its) {
		if r.OK != (r.Name == "npm cache") {
			t.Errorf("%+v", r)
		}
	}
	if exists(idle) || !exists(busyDir) || !exists(cwd) {
		t.Fatal("wrong folders moved")
	}
	if _, err := undo(); err != nil || !exists(idle+"/a") {
		t.Fatal("not restored", err)
	}
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Skip(err)
	}
	defer l.Close()
	me := procFS("/proc")[os.Getpid()]
	if want := l.Addr().String()[len("127.0.0.1"):]; !strings.Contains(strings.Join(me.ports, " "), want) {
		t.Fatalf("port %s not in %v", want, me.ports)
	}
}

func TestLookedAfter(t *testing.T) {
	for cg, want := range map[string]bool{
		"0::/system.slice/nginx.service\n": true, "0::/system.slice/docker-abc.scope\n": true, "0::/kubepods/x\n": true,
		"0::/user.slice/user-0.slice/session-12.scope\n": false, "0::/user.slice/user-1000.slice/user@1000.service/app.slice/x.scope\n": false,
	} {
		if lookedAfter(cg) != want {
			t.Error(cg)
		}
	}
}

func gitRun(t *testing.T, dir string, args ...string) {
	t.Helper()
	c := exec.Command("git", append([]string{"-C", dir, "-c", "user.name=a", "-c", "user.email=a@b", "-c", "commit.gpgsign=false"}, args...)...)
	if o, e := c.CombinedOutput(); e != nil {
		t.Fatal(args, string(o))
	}
}

func age(t *testing.T, root string, days int) {
	old := time.Now().Add(-time.Duration(days) * 24 * time.Hour)
	filepath.WalkDir(root, func(p string, _ os.DirEntry, _ error) error { os.Chtimes(p, old, old); return nil })
}

// The case that made 0.4 look useless: T3 workspaces it never even listed.
func TestAgentWorkspaces(t *testing.T) {
	fixture(t)
	repo := inHome("dev/shop")
	put(t, repo+"/package.json", `{"name":"shop"}`, 0o644)
	put(t, repo+"/.gitignore", "node_modules\n.env\n", 0o644)
	gitRun(t, filepath.Dir(repo), "init", "-q", "shop")
	gitRun(t, repo, "add", ".")
	gitRun(t, repo, "commit", "-qm", "x")
	w := func(name string) string { return inHome(".t3/worktrees/shop", name) }
	for _, n := range []string{"done", "dirty", "env", "fresh", "detached"} {
		gitRun(t, repo, "worktree", "add", "-q", "-b", "t3/"+n, w(n))
		put(t, w(n)+"/node_modules/a", big, 0o644)
	}
	gitRun(t, repo, "worktree", "add", "-q", "-b", "cc", repo+"/.claude/worktrees/cc")
	put(t, w("dirty")+"/new.ts", "x", 0o644)
	put(t, w("env")+"/.env", "SECRET=1", 0o644)
	gitRun(t, w("detached"), "checkout", "-q", "--detach")
	gitRun(t, w("detached"), "commit", "-q", "--allow-empty", "-m", "lost")
	put(t, w("shop-notes")+"/log.txt", big, 0o644)
	for _, n := range []string{"done", "dirty", "env", "detached", "shop-notes"} {
		age(t, w(n), 30)
	}
	age(t, repo+"/.git/worktrees", 30)
	put(t, w("fresh")+"/node_modules/b", "x", 0o644)
	now := time.Now()
	os.Chtimes(w("fresh")+"/package.json", now, now)
	its := scanSpaces()
	if len(its) != 7 {
		t.Fatalf("%d: %+v", len(its), its)
	}
	for name, want := range map[string]string{"shop/done": "stay in ~/dev/shop", "shop/dirty": "uncommitted", "shop/env": ".env", "shop/fresh": "this week", "shop/detached": "no branch", "shop-notes": "left next to"} {
		i := find(its, name)
		if i == nil || !strings.Contains(i.Why, want) || (i.Risk == Safe) != (name == "shop/done") {
			t.Errorf("%s: %+v", name, i)
		}
	}
	if c := find(its, "shop/cc"); c == nil || !strings.HasPrefix(c.Detail, "Claude Code") {
		t.Errorf("claude: %+v", c)
	}
	d := find(its, "shop/done")
	if r := apply([]Item{*d}); !r[0].OK || exists(w("done")) {
		t.Fatalf("%+v", r)
	}
	if _, err := undo(); err != nil {
		t.Fatal(err)
	}
	gitRun(t, w("done"), "status") // git still knows it after coming back
}

func TestProjectCopies(t *testing.T) {
	fixture(t)
	mk := func(p, name string, files, days int) string {
		d := inHome(p)
		put(t, d+"/package.json", `{"name":"`+name+`"}`, 0o644)
		for i := 0; i < files; i++ {
			put(t, fmt.Sprintf("%s/src/%s%d.ts", d, name, i), strings.Repeat("a", 10+i), 0o644)
		}
		put(t, d+"/node_modules/x", big, 0o644)
		age(t, d, days)
		return d
	}
	mk("dev/shop", "shop", 20, 1)
	mk("shop-old", "shop", 18, 200)
	mk("Desktop/shop copy", "shop", 20, 100)
	mk("dev/other", "other", 20, 5)
	tiny := mk("tiny1", "vite-project", 2, 5)
	mk("tiny2", "vite-project", 2, 9)
	its := scanProjects()
	var got []string
	for _, i := range its {
		if strings.HasPrefix(i.ID, "copy:") {
			got = append(got, i.Name)
			if !strings.Contains(i.Detail, "~/dev/shop") || i.Risk != Check {
				t.Errorf("%+v", i)
			}
		}
	}
	sort.Strings(got)
	if strings.Join(got, ",") != "shop copy,shop-old" {
		t.Fatalf("%v (tiny %s)", got, tiny)
	}
	o := find(its, "shop-old")
	if r := apply([]Item{*o}); !r[0].OK || exists(inHome("shop-old")) {
		t.Fatalf("%+v", r)
	}
	if _, err := undo(); err != nil || !exists(inHome("shop-old/package.json")) {
		t.Fatal(err)
	}
}

func TestSameRepoClones(t *testing.T) {
	fixture(t)
	a := inHome("a")
	put(t, a+"/x", "x", 0o644)
	gitRun(t, home, "init", "-q", "a")
	gitRun(t, a, "add", ".")
	gitRun(t, a, "commit", "-qm", "x")
	gitRun(t, home, "clone", "-q", a, inHome("b"))
	age(t, inHome("b"), 50)
	c := find(scanProjects(), "b")
	if c == nil || !strings.Contains(strings.Join(c.Facts, "|"), "same git history|") || !strings.Contains(strings.Join(c.Facts, "|"), "also in the newer") {
		t.Fatalf("%+v", c)
	}
}

func TestToolchainsAreNotCopies(t *testing.T) {
	for _, c := range []struct {
		a, b string
		want bool
	}{{"/h/tc/go/1.27.5/arm64/src", "/h/tc/go/1.26.1/arm64/src", true}, {"/h/go1.26.1/src", "/h/go1.27.0/src", true}, {"/h/shop", "/h/shop-old", false}, {"/h/shop-v2", "/h/shop-v3", false}, {"/h/shop", "/h/shop", false}} {
		if onlyVersionDiffers(c.a, c.b) != c.want {
			t.Error(c)
		}
	}
}

func TestGuardProject(t *testing.T) {
	fixture(t)
	for _, d := range []string{"Documents", "stuff", "app"} {
		os.MkdirAll(inHome(d), 0o755)
	}
	put(t, inHome("Documents/package.json"), "{}", 0o644)
	put(t, inHome("app/package.json"), "{}", 0o644)
	if guardProject(inHome("Documents")) == nil || guardProject(inHome("stuff")) == nil || guardProject(home) == nil || guardProject("/etc") == nil || guardProject(inHome("app")) != nil {
		t.Fatal("wrong")
	}
}

func TestOldVersionsAndSizes(t *testing.T) {
	fixture(t)
	for i, v := range []string{"2.1.1", "2.1.2", "2.1.3"} {
		p := inHome(".local/share/claude/versions", v)
		put(t, p, big, 0o755)
		at := time.Now().Add(time.Duration(i-5) * time.Hour)
		os.Chtimes(p, at, at)
	}
	link(t, inHome(".local/share/claude/versions/2.1.3"), inHome(".local/bin/claude"))
	if o := oldVersions(); len(o) != 2 || strings.HasSuffix(o[0].Detail, "2.1.3") || o[0].Risk != Safe {
		t.Fatalf("%+v", o)
	}
	for s, n := range map[string]int64{"12.3GB": 12300000000, "512kB": 512000, "0B": 0, "x": 0} {
		if parseSize(s) != n {
			t.Error(s, parseSize(s))
		}
	}
	if s := aiTrouble("Invalid API key · Please run /login", errors.New("exit status 1")); !strings.Contains(s, "not signed in") {
		t.Error(s)
	}
	if s := aiTrouble("\n\x1b[31mOverloaded\n", errors.New("exit status 1")); !strings.Contains(s, "Overloaded") {
		t.Error(s)
	}
}

func TestBig(t *testing.T) {
	fixture(t)
	put(t, inHome(".claude/projects/log"), strings.Repeat("x", 320*MB), 0o644)
	put(t, inHome("small/a"), "x", 0o644)
	if b := scanBig(); len(b) != 1 || b[0].Name != "~/.claude" {
		t.Fatalf("%+v", b)
	}
}

func TestPlist(t *testing.T) {
	p := parsePlist(`<?xml version="1.0"?><!DOCTYPE plist><!-- a > b --><plist><dict><key>A</key><string>x &amp; &lt;y&gt;</string><key>L</key><array><string>1</string><dict><key>B</key><true/></dict></array><key>E</key><string/><key>Z</key><integer>5</integer></dict></plist>`)
	l, _ := p["L"].([]any)
	if p["A"] != "x & <y>" || p["Z"] != "5" || p["E"] != "" || len(l) != 2 || l[1].(plist)["B"] != true {
		t.Fatalf("%#v", p)
	}
	for _, bad := range []string{"", "<", "<dict>", "<dict><key>", "<dict><key>a</key>", strings.Repeat("<dict><key>a</key>", 1000)} {
		parsePlist(bad) // must return
	}
}

func TestCompare(t *testing.T) {
	a := bench{Free: 41e9, Shell: 1000, Startup: 3, Left: 8e8, Dups: 2}
	b := bench{Free: 78e9, Shell: 1060, Startup: 2, Left: 0, Dups: 3}
	l := compare(a, b, 80)
	for i, want := range []string{"", "+37.0 GB", "same", "−1", "−800 MB", "+1"} {
		if !strings.HasSuffix(strip(l[i]), want) {
			t.Errorf("%q wants %q", strip(l[i]), want)
		}
	}
	noColor = false
	l = compare(a, b, 80)
	if !strings.Contains(l[5], string(warn)) {
		t.Error("getting worse must not look good")
	}
}

func TestHistoryAndExplain(t *testing.T) {
	root := fixture(t)
	put(t, inHome(".zsh_history"), ": 1700000000:0;TOKEN=abc ffmpeg -i x | jq .\n: 1700000500:0;sudo ffmpeg\n"+strings.Repeat("ls\n", 300), 0o600)
	m, n := history()
	if m["ffmpeg"].n != 2 || m["ffmpeg"].last != 1700000500 || m["jq"].n != 1 || n != 302 {
		t.Fatalf("%+v %d", m, n)
	}
	if f := find(scanCLIs(), "ffmpeg"); f == nil || !strings.Contains(strings.Join(f.Facts, "|"), "typed 2 times, last") || strings.Contains(fmt.Sprint(*f), "abc") {
		t.Fatalf("%+v", f)
	}
	put(t, root+"/stub/claude", "#!/bin/sh\ncat > "+root+"/sent\necho 'Here: {\"0\":\"Converts video.\\u001b[31m\",\"9\":\"x\"}'\n", 0o755)
	a, err := explain("tools", []Item{{ID: "a", Name: "ffmpeg", Detail: "/Users/me/secret"}, {ID: "b", Name: "zz"}})
	if err != nil || len(a) != 1 || a["a"] != "Claude: Converts video.[31m" {
		t.Fatalf("%q %v", a, err)
	}
	if s, _ := os.ReadFile(root + "/sent"); strings.Contains(string(s), "secret") {
		t.Fatal("sent a path")
	}
}

func TestPickNumbers(t *testing.T) {
	if n, e := pickNumbers("Sure [ok]:\n[1, 2]\n", 3); e != nil || len(n) != 2 {
		t.Fatal(n, e)
	}
	for _, s := range []string{"no", "[9]", "[-1]", `["a"]`, "][", ""} {
		if _, e := pickNumbers(s, 3); e == nil {
			t.Error("accepted", s)
		}
	}
}

func TestGuard(t *testing.T) {
	root := fixture(t)
	for _, d := range []string{".ssh", ".SSH2", "Documents", "Library/Keychains", ".config/gh", "Library/Caches/ok", ".atom"} {
		os.MkdirAll(inHome(d), 0o755)
	}
	os.MkdirAll(root+"/outside/x", 0o755)
	link(t, root+"/outside", inHome("sneaky"))
	link(t, root+"/outside", inHome("Library/Caches/ln"))
	for _, p := range []string{home, "/", root + "/outside", inHome(".ssh"), inHome("Documents"), inHome("Library"), inHome("Library/Keychains"), inHome(".config/gh"),
		inHome("sneaky/x"), inHome("Library/Caches/ln"), home + "/a/../.ssh", inHome("nope")} {
		if guard(p) == nil {
			t.Errorf("allowed %s", p)
		}
	}
	for _, p := range []string{inHome("Library/Caches/ok"), inHome(".atom")} {
		if e := guard(p); e != nil {
			t.Errorf("blocked %s: %v", p, e)
		}
	}
}

func TestProjects(t *testing.T) {
	fixture(t)
	r := inHome("Desktop/my app")
	put(t, r+"/package.json", "{}", 0o644)
	put(t, r+"/.gitignore", "node_modules\n", 0o644)
	put(t, r+"/node_modules/a", big, 0o644)
	put(t, r+"/crate/Cargo.toml", "", 0o644)
	put(t, r+"/crate/target/main.rs", big, 0o644) // untracked, not ignored: may be source
	put(t, r+"/vendor/package.json", "{}", 0o644)
	put(t, r+"/vendor/node_modules/kept", big, 0o644)
	for _, a := range [][]string{{"init", "-q"}, {"add", "package.json", ".gitignore"}, {"add", "-f", "vendor"}, {"-c", "user.name=a", "-c", "user.email=a@b", "-c", "commit.gpgsign=false", "commit", "-qm", "x"}} {
		c := exec.Command("git", append([]string{"-C", r}, a...)...)
		c.Env = append(os.Environ(), "GIT_COMMITTER_DATE=2024-01-01T00:00:00Z")
		if o, e := c.CombinedOutput(); e != nil {
			t.Fatal(string(o))
		}
	}
	its := scanProjects()
	if a := find(its, "my app/node_modules"); a == nil || a.Risk != Safe {
		t.Fatalf("%+v", its)
	}
	if find(its, "my app/crate/target") != nil {
		t.Fatal("offered files git does not ignore")
	}
	if find(its, "my app/vendor/node_modules") != nil {
		t.Fatal("offered files that are committed to git")
	}
	if p := find(its, "my app"); p == nil || !strings.Contains(p.Detail, "only copy") || !strings.Contains(p.Cmd, "mv -n '") {
		t.Fatalf("%+v", p)
	}
}

func TestStop(t *testing.T) {
	fixture(t)
	c := exec.Command("sleep", "60")
	c.Start()
	pid := c.Process.Pid
	res := apply([]Item{{Name: "x", Action: &Action{Kind: "stop", PID: pid, Ident: "someone else"}}})
	if res[0].Msg != "already gone" || c.Process.Signal(syscall.Signal(0)) != nil {
		t.Fatal("stopped a recycled pid", res)
	}
	apply([]Item{{Name: "x", Action: &Action{Kind: "stop", PID: pid, Ident: ident(pid)}}})
	done := make(chan error, 1)
	go func() { done <- c.Wait() }()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		c.Process.Kill()
		t.Fatal("not stopped")
	}
}

func TestFrameFits(t *testing.T) {
	for _, sz := range [][2]int{{48, 16}, {60, 20}, {80, 24}, {100, 30}, {200, 60}} {
		u := &ui{about: map[string]string{}, w: sz[0], h: sz[1], demo: true, items: map[string][]Item{}, done: map[string]bool{}, sel: map[string]bool{}, free: 41e9, cap: 460e9, held: 5e9, moved: 5e9, shown: 366e8}
		for _, s := range sections {
			u.items[s.Key], u.done[s.Key] = demoItems(s.Key), true
			for _, i := range u.items[s.Key] {
				u.sel[i.ID] = i.Selectable()
			}
		}
		u.results = []result{{"some very long name that will not fit", false, "in use right now, quit the app and retry"}}
		for g := range sections {
			u.g, u.cur, u.top = g, 0, 0
			for _, scr := range []string{"home", "group", "confirm", "working", "after", "erase", "help"} {
				for _, typing := range []bool{false, true} {
					u.screen, u.typing, u.text = scr, typing, ""
					f := u.frame()
					if len(f) != u.h {
						t.Errorf("%v %d %s: %d lines", sz, g, scr, len(f))
					}
					for _, l := range f {
						if n := sw(strip(l)); n > u.w-2 {
							t.Errorf("%v %d %s: %d wide: %q", sz, g, scr, n, strip(l))
						}
					}
				}
			}
		}
	}
}

func TestEraseNeedsY(t *testing.T) {
	u := &ui{demo: true, screen: "erase", back: "after", sel: map[string]bool{}}
	u.press("enter", nil)
	if u.screen != "erase" {
		t.Fatal("enter left the erase question")
	}
	u.press("esc", nil)
	if u.screen != "after" {
		t.Fatal(u.screen)
	}
}

func strip(s string) string {
	for {
		i := strings.Index(s, "\x1b[")
		if i < 0 {
			return s
		}
		s = s[:i] + s[i+strings.Index(s[i:], "m")+1:]
	}
}
