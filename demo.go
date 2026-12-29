package main

import "strings"

// Made-up machine for `seiri demo`. Never reaches the real apply().
func demoItems(k string) []Item {
	const G = 1 << 30
	mv := func(n, p string, r Risk, gb float64, why string) Item {
		return Item{Name: n, Detail: p, Risk: r, Size: int64(gb * G), Reclaim: true, Why: why, Facts: []string{p}, Action: &Action{Kind: "move"}}
	}
	var l []Item
	switch k {
	case "spaces":
		tip := "T3 can do this by itself: Settings, Worktrees, Cleanup. It is off by default."
		for _, x := range []struct {
			n, d string
			r    Risk
			g    float64
			w    string
		}{{"shop/t3code-025ffcf1", "T3 Code, 41 days ago, t3/theme-work", Safe, 1.6, "A full checkout made for one task. Everything in it is committed, and the commits stay in ~/dev/shop."},
			{"shop/t3code-3ee6cb93", "T3 Code, 23 days ago, t3/cart-fix", Safe, 1.5, "A full checkout made for one task. Everything in it is committed, and the commits stay in ~/dev/shop."},
			{"shop/t3code-91bd0c2e", "T3 Code, 2 days ago, t3/search", Check, 1.5, "A full checkout made for one task. It has 4 uncommitted changes that exist only here."},
			{"api/review-auth", "Claude Code, 34 days ago, worktree-review-auth", Safe, .9, "A full checkout made for one task. Everything in it is committed, and the commits stay in ~/dev/api."}} {
			i := mv(x.n, x.d, x.r, x.g, x.w)
			i.Facts = []string{"~/.t3/worktrees/" + x.n}
			if strings.HasPrefix(x.d, "T3") {
				i.Facts = append(i.Facts, tip)
			}
			l = append(l, i)
		}
	case "big":
		for _, x := range []struct {
			n, a string
			g    float64
		}{{"~/Library/Developer", "Xcode, simulators and build output", 48}, {"~/Library/Application Support", "Data of your apps", 31}, {"~/Downloads", "Your downloads", 12}} {
			l = append(l, Item{Name: x.n, Detail: x.a, About: x.a, Risk: Info, Size: int64(x.g * G), Why: "One of the biggest folders on this disk. seiri does not touch it from here."})
		}
	case "junk":
		l = []Item{
			mv("Xcode DerivedData", "~/Library/Developer/Xcode/DerivedData", Safe, 18.4, "Build output and indexes. Xcode recreates it on the next build."),
			mv("npm cache", "~/.npm/_cacache", Safe, 6.2, "Downloaded package tarballs. npm refills it on the next install."),
			mv("Homebrew downloads", "~/Library/Caches/Homebrew", Safe, 4.1, "Bottles of packages that are already installed."),
			mv("pip cache", "~/Library/Caches/pip", Safe, 2.3, "Downloads and build results. The tool recreates them when needed."),
			{Name: "Docker build cache", Detail: "212 in total, 0 in use", Risk: Check, Size: 9 * G, Reclaim: true, Why: "Layers from old builds. The next build is slower once.", Cmd: "docker builder prune"},
			mv("ms-playwright cache", "~/Library/Caches/ms-playwright", Check, 3.1, "Holds something you installed: browsers, AI models or environments. Clearing it means a long download."),
			mv("iOS device symbols", "~/Library/Developer/Xcode/iOS DeviceSupport", Check, 9.7, "Debug symbols for iPhones you have plugged in. Copied again on the next connect."),
			mv("Blender-4.dmg", "~/Downloads/Blender-4.dmg", Check, .4, "An installer you downloaded and most likely already ran."),
			mv(".atom", "~/.atom", Check, .3, "Settings and data of a tool that looks uninstalled."),
		}
	case "clis":
		d := func(n, det, m, why, cmd string, f ...string) Item {
			return Item{Name: n, Detail: det, Metric: m, Risk: Check, Why: why, Cmd: cmd, Facts: f}
		}
		l = []Item{
			d("ffmpeg", "keep brew  (manual, brew 8.0)", "2 copies", "Installed 2 times. Updating one copy does not update the one you run.", "rm -i '/usr/local/bin/ffmpeg'", "▸ manual  /usr/local/bin/ffmpeg", "  brew 8.0  /opt/homebrew/bin/ffmpeg"),
			d("node", "keep nvm  (nvm 22.12.0, brew 25.1.0)", "2 copies", "Installed 2 times. Updating one copy does not update the one you run.", "brew uninstall 'node'", "also: npm, npx, corepack", "▸ nvm 22.12.0  ~/.nvm/versions/node/v22.12.0/bin/node", "  brew 25.1.0  /opt/homebrew/bin/node"),
			d("node (nvm)", "v18.20.4 · v20.18.1 · v22.12.0", "", "3 versions side by side. Global packages live inside each version, so list them before removing one.", "# nvm uninstall 'v18.20.4'", "v18.20.4  612 MB", "v20.18.1  840 MB", "v22.12.0  1.1 GB"),
			d("deno", "/usr/local/bin/deno", "by hand", "Installed by hand, and you have not typed it once. Services and scripts may still call it.", "brew install 'deno' && rm -i '/usr/local/bin/deno'", "never typed in your last 9400 commands (scripts and editors may still use it)", "Homebrew has a formula with this name; check it is the same tool"),
		}
		l[2].Size = 2.5 * G
		l = append(l, Item{Name: "httpie", Metric: "brew 3.2.4", Risk: Check, About: "User-friendly cURL replacement (command-line HTTP client)", Why: "You installed this yourself but have not typed it once. Editors and scripts may still call it.", Cmd: "brew uninstall 'httpie'"})
		for _, n := range []string{"claude|npm 2.1.0|Use Claude, right from your terminal", "gh|brew 2.83.0|GitHub command-line tool", "jq|brew 1.8.1|Lightweight and flexible command-line JSON processor", "ripgrep|brew 15.1.0|Search tool like grep and The Silver Searcher", "yt-dlp|brew 2026.12.1|Feature-rich command-line audio/video downloader"} {
			p := strings.Split(n, "|")
			a, b := p[0], p[1]
			l = append(l, Item{Name: a, Metric: b, About: p[2], Risk: Info, Why: "Installed through " + strings.Fields(b)[0] + "."})
		}
	case "apps":
		l = []Item{{Name: "Unity Hub", Detail: "last opened 14 months ago", Risk: Check, Size: 11 * G, Why: "You have not opened this in over six months.", Reclaim: true, Facts: []string{"with ~/Library/Application Support/com.unity3d.unityhub  1.4 GB"}, Action: &Action{Kind: "app"}},
			{Name: "GarageBand", Detail: "last opened 2 years ago", Risk: Check, Size: 1229 << 20, Why: "You have not opened this in over six months.", Facts: []string{"/Applications/GarageBand.app"}},
			{Name: "Xcode", Detail: "last opened 3 days ago", Risk: Info, Size: 12 * G, Why: "Installed app."}, {Name: "Figma", Detail: "last opened today", Risk: Info, Size: .5 * G, Why: "Installed app."}}
	case "startup":
		l = []Item{{Name: "com.oldvpn.helper", Detail: "at your login", Metric: "orphan", Risk: Safe, Why: "Points at a program that no longer exists. macOS still tries it.", Facts: []string{"runs /Applications/OldVPN.app/Contents/MacOS/helper"}, Action: &Action{Kind: "agent"}},
			{Name: "homebrew.mxcl.postgresql@16", Detail: "at your login", Metric: "keeps alive", Risk: Check, Why: "A Homebrew service you started once. It has run at every login since.", Cmd: "brew services stop 'postgresql@16'"},
			{Name: "com.google.keystone.agent", Detail: "at your login", Metric: "every 1h0m0s", Risk: Check, Why: "A background updater. Turning it off means that app stops updating itself.", Action: &Action{Kind: "agent"}}}
	case "procs":
		l = []Item{{Name: "node", Detail: ":5173  ~/dev/old-site  up 6 days", Risk: Check, Size: 780 << 20, Why: "A dev process that has been running for 6 days. The terminal that started it is gone.", Action: &Action{Kind: "stop"}},
			{Name: "Google Chrome", Detail: "41 processes  12% cpu", Risk: Info, Size: 5222 << 20, Why: "Memory is summed over all its processes.", Cmd: "osascript -e 'quit app \"Google Chrome\"'"}, {Name: "Figma", Detail: "9 processes  3% cpu", Risk: Info, Size: 1434 << 20, Why: "Memory is summed over all its processes.", Cmd: "osascript -e 'quit app \"Figma\"'"}}
	case "projects":
		l = []Item{{Name: "shop-old", Detail: "older copy of ~/dev/shop, 7 months ago", Risk: Check, Size: 1843 << 20, Reclaim: true, Why: "The same project as ~/dev/shop, which you changed more recently (yesterday).", Facts: []string{"~/shop-old", "same git history", "its latest commit is also in the newer one"}, Action: &Action{Kind: "project"}},
			{Name: "shop-v2 copy", Detail: "older copy of ~/dev/shop, 4 months ago", Risk: Check, Size: 1310 << 20, Reclaim: true, Why: "The same project as ~/dev/shop, which you changed more recently (yesterday).", Facts: []string{"~/Desktop/shop-v2 copy", "82% of the files match", "3 files are only in this copy"}, Action: &Action{Kind: "project"}},
			mv("old-site/node_modules", "last commit 9 months ago", Safe, 1.9, "Rebuilt by your package manager's install. The project has been quiet for months."),
			mv("engine-test/target", "last commit 7 months ago", Safe, 3.8, "Rebuilt by cargo build. The project has been quiet for months."),
			{Name: "client-landing", Detail: "last commit 3 months ago · 4 uncommitted · no remote, only copy", Risk: Info, Size: 210 << 20, Why: "Has work that exists only on this Mac. Push it before you clean anything here.", Cmd: "mkdir -p ~/dev && mv -n ~/Desktop/client-landing ~/dev/"}}
	case "speed":
		l = []Item{{Name: "Free disk", Detail: "41 GB of 460 GB", Metric: "8%", Risk: Check, Why: "macOS needs free space for swap and updates. This low, everything can stutter. Start with Junk."},
			{Name: "Terminal start", Detail: "median of five starts", N: 1340, Metric: "1340 ms", Risk: Check, Why: "You wait this long for every new tab. These lines are the usual causes:", Facts: []string{".zshrc:14  loads nvm; lazy-load it or switch to fnm", ".zshrc:31  oh-my-zsh; trim the plugin list"}},
			{Name: "Swap in use", Detail: "memory pushed out to disk", Metric: "1.2 GB", Risk: Info, Why: "Little or no swapping, so memory is not your bottleneck."}}
	}
	for i := range l {
		l[i].ID = "demo:" + k + ":" + l[i].Name
	}
	if k == "speed" {
		l[1].ID = "speed:shell"
	}
	return l
}
