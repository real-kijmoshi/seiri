package main

import (
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"strings"
	"syscall"
	"time"
)

type ui struct {
	w, h      int
	items     map[string][]Item
	done      map[string]bool
	gen       int
	screen    string // home | group | confirm | working | after | erase | help
	back      string
	g         int // group under the cursor on home
	cur, top  int
	scroll    int
	sel       map[string]bool
	text      string // what is being typed: a wish on home, a filter in a group
	typing    bool
	asking    bool
	toast     string
	free, cap int64
	held      int64 // bytes set aside
	shown     int64 // the big number, eased towards its target
	began     time.Time
	results   []result
	before    bench
	moved     int64
	erased    bool
	demo      bool
	gone      map[string]bool
	about     map[string]string // answers from the assistant, by item
}

type scanned struct {
	gen   int
	key   string
	items []Item
}
type applied []result
type answered struct {
	ids []string
	err error
}
type explained struct {
	about map[string]string
	err   error
}
type held int64
type erased struct{ err error }

func (u *ui) scan(ch chan any) {
	u.gen++
	u.done = map[string]bool{}
	if u.items == nil {
		u.items = map[string][]Item{}
	}
	if !u.demo {
		u.free, u.cap = disk()
		go func() { ch <- held(du(dataDir("held"))) }()
	}
	for i, s := range sections {
		go func(gen, i int, s Section) {
			if !u.demo {
				ch <- scanned{gen, s.Key, s.Scan()}
				return
			}
			time.Sleep(time.Duration(150+i*150) * time.Millisecond)
			var l []Item
			for _, it := range demoItems(s.Key) {
				if !u.gone[it.ID] {
					l = append(l, it)
				}
			}
			ch <- scanned{gen, s.Key, l}
		}(u.gen, i, s)
	}
}

func (u *ui) scanning() bool { return len(u.done) < len(sections) }
func (u *ui) sec() Section   { return sections[u.g] }

func (u *ui) visible() []Item {
	all := u.items[u.sec().Key]
	if u.screen != "group" || u.text == "" {
		return all
	}
	var out []Item
	for _, i := range all {
		if strings.Contains(strings.ToLower(i.Name+" "+i.Detail+" "+i.Metric), strings.ToLower(u.text)) {
			out = append(out, i)
		}
	}
	return out
}

func (u *ui) chosen() (acts, cmds []Item) {
	for _, s := range sections {
		for _, i := range u.items[s.Key] {
			if u.sel[i.ID] && i.Action != nil {
				acts = append(acts, i)
			} else if u.sel[i.ID] {
				cmds = append(cmds, i)
			}
		}
	}
	return
}

// space adds up what a group could give back and what is selected in it.
func (u *ui) space(key string) (could, picked int64) {
	for _, i := range u.items[key] {
		if i.Reclaim {
			if i.Risk != Info || u.sel[i.ID] {
				could += i.Size
			}
			if u.sel[i.ID] && i.Action != nil {
				picked += i.Size
			}
		}
	}
	return
}

func (u *ui) picked() (n int64) {
	for _, s := range sections {
		_, p := u.space(s.Key)
		n += p
	}
	return
}

// input -----------------------------------------------------------------------

func (u *ui) press(k string, ch chan any) (quit bool) {
	if k == "ctrl-c" {
		return u.screen != "working"
	}
	u.toast = ""
	if u.typing {
		switch k {
		case "enter":
			u.typing = false
			if u.screen == "home" && u.text != "" {
				u.asking = true
				var list []Item
				for _, s := range sections {
					for _, it := range u.items[s.Key] {
						if it.Selectable() {
							list = append(list, it)
						}
					}
				}
				go func(want string) {
					ids, err := ask(want, list)
					ch <- answered{ids, err}
				}(u.text)
			}
		case "esc":
			u.typing, u.text = false, ""
		case "backspace":
			if r := []rune(u.text); len(r) > 0 {
				u.text = string(r[:len(r)-1])
			}
		default:
			if len([]rune(k)) == 1 {
				u.text += k
			}
		}
		u.cur = 0
		return
	}
	move := func(p *int, n int) {
		switch k {
		case "down", "j":
			*p++
		case "up", "k":
			*p--
		case "pgdn":
			*p += 10
		case "pgup":
			*p -= 10
		case "home":
			*p = 0
		case "end":
			*p = n - 1
		}
		*p = max(0, min(*p, n-1))
	}
	clean := func() {
		if a, c := u.chosen(); len(a)+len(c) == 0 {
			u.toast = "Nothing selected yet. Press space on something."
		} else if u.scanning() {
			u.toast = "Still looking, one moment."
		} else {
			u.back, u.screen, u.scroll = u.screen, "confirm", 0
		}
	}
	switch u.screen {
	case "help":
		u.screen = "home"
	case "home":
		if u.asking {
			return k == "q"
		}
		move(&u.g, len(sections))
		switch k {
		case "q":
			return true
		case "right", "l", "tab":
			u.screen, u.cur, u.top, u.text = "group", 0, 0, ""
		case " ":
			u.toggle(u.items[u.sec().Key])
		case "enter":
			clean()
		case "/":
			if assistant() == nil && !u.demo {
				u.toast = "Install Claude Code or Codex to use this."
			} else if u.scanning() {
				u.toast = "Still looking, one moment."
			} else {
				u.typing, u.text = true, ""
			}
		case "u":
			u.undo(ch)
		case "x":
			if u.held > 0 {
				u.back, u.screen = "home", "erase"
			}
		case "r":
			u.scan(ch)
		case "?":
			u.screen = "help"
		}
	case "group":
		v := u.visible()
		move(&u.cur, len(v))
		switch k {
		case "left", "h", "esc", "q", "tab":
			if k == "esc" && u.text != "" {
				u.text = ""
				return
			}
			u.screen, u.text = "home", ""
		case " ":
			if u.cur < len(v) {
				if v[u.cur].Selectable() {
					u.sel[v[u.cur].ID] = !u.sel[v[u.cur].ID]
					u.cur = min(u.cur+1, len(v)-1)
				} else {
					u.toast = "This one is only information."
				}
			}
		case "a":
			u.toggle(v)
		case "i":
			var list []Item
			for _, it := range v {
				if it.About == "" && len(list) < 150 {
					list = append(list, it)
				}
			}
			switch {
			case len(list) == 0:
				u.toast = "Everything here already has a description."
			case u.demo:
				u.know(map[string]string{"demo:clis:deno": "Claude: Runs JavaScript and TypeScript programs, an alternative to Node.js."})
			case assistant() == nil:
				u.toast = "Install Claude Code or Codex to use this."
			case !u.asking:
				u.asking = true
				go func(kind string) {
					m, err := explain(kind, list)
					ch <- explained{m, err}
				}(u.sec().Title)
			}
		case "/":
			u.typing, u.text = true, ""
		case "enter":
			clean()
		}
	case "confirm":
		switch k {
		case "down", "j":
			u.scroll++
		case "up", "k":
			u.scroll--
		case "esc", "left", "q", "n":
			u.screen = u.back
		case "enter", "y":
			u.before, u.moved, u.erased, u.shown = u.bench(), u.picked(), false, u.picked()
			u.screen, u.began = "working", time.Now()
			acts, _ := u.chosen()
			go func() {
				var r []result
				if u.demo {
					for _, a := range acts {
						r = append(r, result{a.Name, true, "demo"})
					}
				} else {
					r = apply(acts)
				}
				time.Sleep(time.Until(u.began.Add(1200 * time.Millisecond))) // let the sweep finish
				ch <- applied(r)
			}()
		}
	case "after":
		switch k {
		case "enter", "esc", "q", "left":
			u.screen = "home"
		case "x":
			if u.held > 0 {
				u.back, u.screen = "after", "erase"
			}
		case "u":
			u.undo(ch)
		}
	case "erase":
		switch k {
		case "y":
			u.screen, u.began, u.shown, u.erased = "working", time.Now(), u.held, true
			go func() {
				if u.demo {
					time.Sleep(700 * time.Millisecond)
					ch <- erased{}
					return
				}
				ch <- erased{purge()}
			}()
		case "enter": // a habit press must not delete
		default:
			u.screen = u.back
		}
	}
	return
}

// toggle flips everything safe in a list, or clears it if that is all on.
func (u *ui) toggle(l []Item) {
	n, on := 0, true
	any := false
	for _, i := range l {
		any = any || u.sel[i.ID]
		if i.Risk == Safe && i.Action != nil {
			n++
			on = on && u.sel[i.ID]
		}
	}
	for _, i := range l {
		if on && any {
			delete(u.sel, i.ID)
		} else if i.Risk == Safe && i.Action != nil {
			u.sel[i.ID] = true
		}
	}
	if n == 0 && !any {
		u.toast = "Nothing here is safe to pick blindly. Press → and choose."
	}
}

// know writes what the assistant said onto the items.
func (u *ui) know(m map[string]string) {
	for id, t := range m {
		u.about[id] = t
	}
	for _, l := range u.items {
		for i := range l {
			if t := u.about[l[i].ID]; t != "" && l[i].About == "" {
				l[i].About = t
			}
		}
	}
}

func (u *ui) undo(ch chan any) {
	if u.demo {
		u.gone, u.held, u.screen, u.toast = map[string]bool{}, 0, "home", "Put back."
		u.scan(ch)
		return
	}
	res, err := undo()
	if err != nil {
		u.toast = "Nothing to undo."
		return
	}
	bad := 0
	for _, r := range res {
		if !r.OK {
			bad++
		}
	}
	u.screen, u.toast = "home", fmt.Sprintf("Put back %d.", len(res)-bad)
	if bad > 0 {
		u.toast += fmt.Sprintf(" %d stayed in ~/.seiri because something new is in their place.", bad)
	}
	u.scan(ch)
}

func (u *ui) bench() bench { return benchOf(u.items, u.free) }

// drawing ---------------------------------------------------------------------

var digits = map[rune][3]string{'0': {"█▀█", "█ █", "▀▀▀"}, '1': {"▀█ ", " █ ", "▀▀▀"}, '2': {"▀▀█", "█▀▀", "▀▀▀"}, '3': {"▀▀█", " ▀█", "▀▀▀"},
	'4': {"█ █", "▀▀█", "  ▀"}, '5': {"█▀▀", "▀▀█", "▀▀▀"}, '6': {"█▀▀", "█▀█", "▀▀▀"}, '7': {"▀▀█", "  █", "  ▀"},
	'8': {"█▀█", "█▀█", "▀▀▀"}, '9': {"█▀█", "▀▀█", "▀▀▀"}, '.': {" ", " ", "▀"}}

// headline is the one number that matters, with two lines beside it.
func (u *ui) headline(w int, n int64, a, b string, st style) []string {
	num, unit, _ := strings.Cut(human(n), " ")
	if u.h < 24 {
		return []string{st.p(num+" "+unit) + " " + bold.p(fit(a, w-sw(num+unit)-2)), muted.p(fit(b, w))}
	}
	out := make([]string, 3)
	used := 0
	for _, r := range num {
		for i := range out {
			out[i] += digits[r][i] + " "
		}
		used += sw(digits[r][0]) + 1
	}
	side := []string{bold.p(fit(unit+" "+a, w-used-2)), muted.p(fit(b, w-used-2)), ""}
	for i := range out {
		out[i] = st.p(out[i]) + "  " + side[i]
	}
	return out
}

// tiles draws the disk as a floor of tiles. Colours match the list below it.
func (u *ui) tiles(w int) []string {
	rows := max(1, min(u.h-21-len(sections)+3, 8))
	cols := (w + 1) / 3
	n := cols * rows
	if u.cap <= 0 {
		return nil
	}
	per := func(b int64) int {
		if b <= 0 {
			return 0
		}
		return max(1, int(float64(b)/float64(u.cap)*float64(n)+.5))
	}
	sweep := 1.0
	if u.screen == "working" {
		sweep = 1 - min(1, time.Since(u.began).Seconds())
	}
	const full, gone = "▄▄", "▁▁"
	dim := func(k string) string { // could go, not selected
		if noColor {
			return "░░"
		}
		return faint[k].p(full)
	}
	var cells []string
	put := func(k int, s string) {
		for ; k > 0; k-- {
			cells = append(cells, s)
		}
	}
	var give int
	type run struct {
		n int
		s string
	}
	var tail []run
	for _, k := range []string{"junk", "projects", "spaces"} {
		could, picked := u.space(k)
		p, c := per(picked), per(could-picked)
		if u.screen == "working" {
			now := int(float64(p) * sweep)
			tail = append(tail, run{c, dim(k)}, run{now, accent.p(full)}, run{p - now, good.p(gone)})
		} else {
			tail = append(tail, run{c, dim(k)}, run{p, accent.p(full)})
		}
		give += p + c
	}
	var apps int64
	for _, i := range u.items["apps"] {
		apps += i.Size
	}
	a, h, f := per(apps), per(u.held), per(u.free)
	put(max(0, n-give-a-h-f), rule.p(full))
	_, ap := u.space("apps")
	pa := min(a, per(ap))
	put(a-pa, faint["apps"].p(full))
	put(pa, accent.p(full))
	put(h, good.p(full))
	for _, r := range tail {
		put(r.n, r.s)
	}
	put(max(0, n-len(cells)), rule.p(gone))
	if u.scanning() && u.screen == "home" { // a light walks the floor while looking
		at := int(time.Since(u.began).Milliseconds()/12) % n
		for i := 0; i < 6; i++ {
			if at-i >= 0 && at-i < len(cells) {
				cells[at-i] = accent.p(full)
			}
		}
	}
	var out []string
	for r := 0; r < rows; r++ {
		out = append(out, strings.Join(cells[r*cols:(r+1)*cols], " "))
	}
	return out
}

func (u *ui) groupRow(n, w int) string {
	s := sections[n]
	its := u.items[s.Key]
	look, on := 0, 0
	var names []string
	for _, i := range its {
		if i.Risk != Info {
			look++
			names = append(names, i.Name)
		}
		if u.sel[i.ID] {
			on++
		}
	}
	could, picked := u.space(s.Key)
	right, hint := "", strings.Join(names[:min(3, len(names))], ", ")
	switch {
	case !u.done[s.Key]:
		hint = "looking…"
	case s.Key == "big" && len(its) > 0:
		hint, right = its[0].Name, human(its[0].Size)
		if len(its) > 1 {
			hint += ", " + its[1].Name
		}
	case look == 0 && s.Key == "apps" && len(its) > 0:
		hint = fmt.Sprintf("%d installed, all in use or small", len(its))
	case look == 0:
		hint = "all good"
	case could > 0:
		right = human(could)
		if picked > 0 && picked < could {
			right = human(picked) + " of " + right
		}
	default:
		right = fmt.Sprint(look)
	}
	if look > 3 && u.done[s.Key] {
		hint += fmt.Sprintf(" +%d", look-3)
	}
	mark := "○"
	if on > 0 {
		mark = "●"
	}
	tw, rwid := 22, 18
	if w < 60 {
		rwid = 10
		right = strings.TrimSpace(right[strings.LastIndex(right, " of ")+1:])
		right = strings.TrimPrefix(right, "of ")
	}
	hw := w - 4 - tw - rwid - 3
	if n == u.g && u.screen == "home" {
		return cursor.p(" "+mark+"  "+fit(s.Title, tw)+fit(hint, hw)+"  "+left(right, rwid)) + cursor.p(" ")
	}
	t := plain
	if look == 0 {
		t = muted
	}
	mst := muted
	if c, ok := faint[s.Key]; ok {
		mst = c
	}
	if on > 0 {
		mst = accent
	}
	return " " + mst.p(mark) + "  " + t.p(fit(s.Title, tw)) + muted.p(fit(hint, hw)) + "  " + t.p(left(right, rwid)) + " "
}

func (u *ui) row(i Item, w int, on bool) string {
	mark := "    "
	ms := riskStyle[i.Risk]
	if u.sel[i.ID] {
		ms = accent
	}
	if i.Selectable() {
		mark = " ○  "
		if u.sel[i.ID] {
			mark = " ●  "
		}
	}
	met := i.Metric
	if met == "" && i.Size > 0 {
		met = human(i.Size)
	}
	mw := 13
	nw := min(30, (w-mw-5)*45/100)
	dw := w - 4 - nw - mw - 1
	if dw < 12 {
		nw, dw = w-4-mw-1, 0
	}
	det := ""
	if dw > 0 {
		t := i.Detail
		if i.About != "" && u.sec().Key == "clis" && !strings.HasPrefix(t, "keep ") {
			t = strings.TrimPrefix(strings.TrimPrefix(i.About, "Claude: "), "Codex: ")
		}
		det = " " + fit(t, dw-2) + " "
	}
	m := left(clean(met), mw)
	if on {
		return cursor.p(mark + fit(i.Name, nw) + det + m + " ")
	}
	st := riskStyle[i.Risk]
	ns := plain
	if u.sel[i.ID] {
		ns = bold
	}
	return ms.p(mark) + ns.p(fit(i.Name, nw)) + muted.p(det) + st.p(m) + " "
}

func (u *ui) detail(w, h int) []string {
	v := u.visible()
	if u.cur >= len(v) {
		return nil
	}
	i := v[u.cur]
	out := []string{bold.p(strings.TrimRight(fit(i.Name, w-14), " ")) + "  " + riskStyle[i.Risk].p(riskWord[i.Risk])}
	for _, l := range wrap(clean(i.About), w) {
		out = append(out, bold.p(fit(l, w)))
	}
	for _, l := range wrap(clean(i.Why), w) {
		out = append(out, fit(l, w))
	}
	foot := ""
	if i.Action != nil {
		foot = good.p(fit(map[string]string{"move": "Gets set aside, can be put back.", "project": "Gets set aside whole, can be put back.", "agent": "Gets turned off, can be put back.", "stop": "Gets asked to quit.", "app": "Uninstalls it with its data, can be put back."}[i.Action.Kind], w))
	} else if i.Cmd != "" {
		foot = faint["apps"].p(fit("$ "+strings.ReplaceAll(i.Cmd, "\n", " ; "), w))
	}
	for _, f := range i.Facts {
		if len(out) < h-1 {
			out = append(out, muted.p(fit(f, w)))
		}
	}
	return append(out[:min(len(out), h-1)], foot)
}

func keysLine(w int, ks ...string) string {
	var b strings.Builder
	n := 0
	for i := 0; i+1 < len(ks); i += 2 {
		l := sw(ks[i]) + 1 + sw(ks[i+1]) + 3
		if n+l-3 > w {
			break
		}
		if i > 0 {
			b.WriteString("   ")
		}
		b.WriteString(bold.p(ks[i]) + " " + muted.p(ks[i+1]))
		n += l
	}
	return b.String()
}

func (u *ui) page(h int, lines []string) []string {
	u.scroll = max(0, min(u.scroll, len(lines)-h))
	return lines[u.scroll:min(len(lines), u.scroll+h)]
}

func (u *ui) frame() []string {
	w, h := u.w-4, u.h
	if u.w < 48 || u.h < 16 {
		return []string{"seiri needs a window of at least 48 × 16."}
	}
	state := human(u.free) + " free of " + human(u.cap)
	if u.demo {
		state = "demo, nothing is touched"
	}
	out := []string{accB.p("整理") + "  " + bold.p("seiri") + strings.Repeat(" ", max(1, w-11-sw(state))) + muted.p(state), ""}
	foot := ""
	room := h - 4
	acts, cmds := u.chosen()
	size := u.picked()
	switch u.screen {
	case "home", "working":
		a, b := "tagged to go", "Free now "+human(u.free)+", after that "+human(u.free+size)
		if u.scanning() {
			a, b = "found so far", fmt.Sprintf("Looking around, %d of %d done", len(u.done), len(sections))
		} else if size == 0 {
			a, b = "tagged", "The rest needs your eye. Press → to look inside."
		}
		if u.screen == "working" {
			a, b = "on its way out", "Nothing is deleted yet"
			if u.erased {
				b = "Deleting for good"
			}
		}
		if u.screen == "home" && u.shown != size {
			u.shown += (size - u.shown) / 3
			if d := size - u.shown; d < 9e7 && d > -9e7 {
				u.shown = size
			}
		}
		out = append(out, u.headline(w, u.shown, a, b, accB)...)
		out = append(out, "")
		if h >= 20 {
			out = append(append(out, u.tiles(w)...), "")
		}
		for n := range sections {
			out = append(out, u.groupRow(n, w))
		}
		if len(out) < h-3 {
			out = append(out, "")
		}
		switch {
		case u.asking:
			out = append(out, accent.p(fit("Thinking about: "+u.text, w)))
		case u.typing:
			out = append(out, accB.p("› ")+fit(u.text+"▏", w-2))
			u.toast = ""
			foot = muted.p(fit("enter sends names, paths and sizes to "+whoAsk()+", never file contents   esc cancel", w))
		case u.held > 0:
			out = append(out, muted.p(fit(human(u.held)+" is set aside.  u puts the last batch back, x deletes it all for good.", w)))
		case !u.scanning():
			out = append(out, muted.p(fit(u.bench().line(), w)))
		}
		if foot == "" && u.screen == "home" {
			go1 := "clean"
			if size > 0 {
				go1 = "clean " + human(size)
			}
			foot = keysLine(w, "enter", go1, "→", "look inside", "space", "on/off", "/", "just say it", "?", "help", "q", "quit")
		}
	case "group":
		s := u.sec()
		dh := 8
		if h < 24 {
			dh = 4
		}
		head := bold.p(s.Title) + "  " + muted.p(strings.TrimRight(fit(s.Blurb, w-sw(s.Title)-2), " "))
		if u.asking {
			head = accent.p(fit("Asking "+whoAsk()+" what these are. Only the names are sent.", w))
		} else if u.typing || u.text != "" {
			head = accB.p("/ ") + fit(u.text+map[bool]string{true: "▏"}[u.typing], w-2)
		}
		out = append(out, head, "")
		v := u.visible()
		lh := room - dh - 3
		if len(v) == 0 {
			out = append(out, muted.p("Nothing here."))
		}
		if u.cur < u.top {
			u.top = u.cur
		}
		u.top = max(0, min(max(u.top, u.cur-lh+1), len(v)-lh))
		for n := u.top; n < min(len(v), u.top+lh); n++ {
			out = append(out, u.row(v[n], w, n == u.cur))
		}
		for len(out) < h-dh-3 {
			out = append(out, "")
		}
		out = append(out, rule.p(strings.Repeat("─", w)))
		out = append(out, u.detail(w, dh)...)
		foot = keysLine(w, "space", "on/off", "a", "all safe", "enter", "clean", "i", "what are these", "/", "find", "←", "back")
	case "confirm":
		l := []string{}
		if len(acts) > 0 {
			t := "Clean this up?"
			if size > 0 {
				t = "Clean up " + human(size) + "?"
			}
			l = append(l, bold.p(t), "")
			verb := map[string]string{"move": "set aside", "project": "set aside", "agent": "turn off", "stop": "quit", "app": "uninstall"}
			for _, a := range acts {
				d := a.Detail
				if a.Action.Path != "" {
					d = tilde(a.Action.Path)
				}
				l = append(l, good.p(fit(verb[a.Action.Kind], 12))+fit(a.Name, 26)+muted.p(fit(d, w-38)))
			}
			l = append(l, "")
			for _, x := range wrap("You can put files and startup items back. Anything still in use is left alone.", w) {
				l = append(l, muted.p(x))
			}
		}
		if len(cmds) > 0 {
			l = append(l, "", bold.p("Then these commands, one at a time. You say yes to each."), "")
			for _, c := range cmds {
				for _, x := range strings.Split(c.Cmd, "\n") {
					l = append(l, faint["apps"].p(fit("$ "+x, w)))
				}
			}
		}
		out = append(out, u.page(room, l)...)
		foot = keysLine(w, "enter", "go", "esc", "back", "↑↓", "scroll")
	case "after":
		a, b := "cleared", "Still on disk until you delete it. Press x to get the space."
		if u.erased {
			b = "Deleted for good."
		}
		if u.moved > 0 {
			out = append(out, u.headline(w, u.moved, a, b, style("1;"+string(good)))...)
		} else {
			out = append(out, bold.p("Done"))
		}
		out = append(out, "")
		if u.scanning() {
			out = append(out, muted.p("Measuring again…"))
		} else {
			out = append(out, compare(u.before, u.bench(), w)...)
			if gain := u.free - u.before.Free; !u.demo && u.erased && gain < u.moved/2 {
				out = append(out, "")
				for _, x := range wrap("macOS can hold deleted space in local snapshots for up to a day, so free space may rise later.", w) {
					out = append(out, muted.p(x))
				}
			}
		}
		out = append(out, "")
		if u.h >= 30 {
			out = append(append(out, u.tiles(w)...), "")
		}
		for _, r := range u.results {
			if !r.OK && len(out) < h-3 {
				out = append(out, warn.p("left  ")+fit(r.Name, 24)+" "+muted.p(fit(r.Msg, w-31)))
			}
		}
		if u.held > 0 {
			foot = keysLine(w, "x", "delete for good", "u", "put it back", "enter", "decide later")
		} else {
			foot = keysLine(w, "enter", "done")
		}
	case "erase":
		out = append(out, bold.p("Delete "+human(u.held)+" for good?"), "")
		for _, x := range wrap("This empties everything set aside, including earlier batches. It cannot be undone.", w) {
			out = append(out, x)
		}
		foot = keysLine(w, "y", "delete", "esc", "keep it")
	case "help":
		l := []string{bold.p("整理 seiri: keep what you need, tag the rest"), ""}
		for _, p := range []string{"seiri looks around and puts a red tag only on what is safe: things that rebuild themselves or are already dead. Press enter to clear them.",
			"Press → to look inside a group and pick more. Orange means look first.",
			"Do not recognise something? Press i inside a group and Claude or Codex tells you what each thing is.",
			"Press / and say what you want, like: free 20 GB but keep Xcode. Claude or Codex picks from the list, you approve.",
			"Cleared files are set aside in ~/.seiri/held. u puts them back, x deletes them and frees the space.",
			"The floor is your disk. Red tiles are tagged and go when you press enter. Sand coloured ones could go, blue ones are apps, green ones are set aside, flat ones are free."} {
			for _, x := range wrap(p, w) {
				l = append(l, x)
			}
			l = append(l, "")
		}
		out = append(out, u.page(room, l)...)
		foot = keysLine(w, "any key", "back")
	}
	for len(out) < h-2 {
		out = append(out, "")
	}
	if u.toast != "" {
		foot = warn.p(strings.TrimRight(fit(u.toast, w), " "))
	}
	return append(out[:h-2], foot, "")
}

func (u *ui) draw() {
	var b strings.Builder
	b.WriteString("\x1b[?2026h\x1b[H")
	for i, l := range u.frame() {
		if i > 0 {
			b.WriteString("\r\n")
		}
		b.WriteString("  " + l + "\x1b[0m\x1b[K")
	}
	b.WriteString("\x1b[J\x1b[?2026l")
	os.Stdout.WriteString(b.String())
}

// terminal session ------------------------------------------------------------

type session struct {
	saved string
	stop  chan bool
}

func (s *session) open(ch chan any) error {
	// min 0 time 1: reads give up after 0.1 s, so the reader can let go of
	// the keyboard when a command needs it.
	if _, err := stty("raw", "-echo", "min", "0", "time", "1"); err != nil {
		return err
	}
	os.Stdout.WriteString("\x1b[?1049h\x1b[?25l\x1b[?7l")
	s.stop = make(chan bool)
	go func() {
		buf := make([]byte, 256)
		for {
			select {
			case <-s.stop:
				return
			default:
			}
			n, err := os.Stdin.Read(buf)
			if err != nil && err != io.EOF {
				ch <- err
				<-s.stop
				return
			}
			for _, k := range keys(buf[:n]) {
				ch <- k
			}
		}
	}()
	return nil
}

func (s *session) close() {
	s.stop <- true
	os.Stdout.WriteString("\x1b[?7h\x1b[?25h\x1b[?1049l")
	stty(s.saved)
}

// runCommands hands the real terminal to each command the user agreed to.
func runCommands(cmds []Item) {
	for i, c := range cmds {
		fmt.Printf("\n%s  %s\n", bold.p(clean(c.Name)), muted.p(fmt.Sprintf("%d of %d", i+1, len(cmds))))
		fmt.Println(faint["apps"].p("$ " + strings.ReplaceAll(c.Cmd, "\n", "\n$ ")))
		fmt.Print("Run it? [y/N] ")
		if a := readLine(); strings.ToLower(a) != "y" {
			fmt.Println(muted.p("Skipped."))
			continue
		}
		x := exec.Command("bash", "-c", c.Cmd)
		x.Stdin, x.Stdout, x.Stderr = os.Stdin, os.Stdout, os.Stderr
		if err := x.Run(); err != nil {
			fmt.Println(warn.p("That did not finish: " + err.Error()))
		}
	}
	fmt.Print("\nPress enter to go back to seiri. ")
	readLine()
}

// readLine takes one byte at a time, so nothing meant for a command is eaten.
func readLine() string {
	var out []byte
	var b [1]byte
	for {
		n, err := os.Stdin.Read(b[:])
		if err != nil || n == 0 || b[0] == '\n' {
			return strings.TrimSpace(string(out))
		}
		out = append(out, b[0])
	}
}

func runUI(demo bool) error {
	saved, err := stty("-g")
	if err != nil {
		return fmt.Errorf("needs a terminal; for scripts use: seiri scan --json")
	}
	s := &session{saved: saved}
	ch := make(chan any, 256)
	sig := make(chan os.Signal, 4)
	signal.Notify(sig, syscall.SIGWINCH, syscall.SIGTERM, syscall.SIGHUP)
	if err := s.open(ch); err != nil {
		return err
	}
	defer s.close()
	u := &ui{demo: demo, screen: "home", sel: map[string]bool{}, gone: map[string]bool{}, about: map[string]string{}, began: time.Now(), free: 41e9, cap: 460e9}
	if !demo {
		u.about = loadAbout()
	}
	u.w, u.h = termSize()
	u.scan(ch)
	t := time.NewTicker(50 * time.Millisecond)
	defer t.Stop()
	first := true
	for {
		u.draw()
	wait:
		select {
		case g := <-sig:
			if g != syscall.SIGWINCH {
				return nil
			}
			u.w, u.h = termSize()
		case <-t.C:
			if !u.scanning() && u.screen != "working" && (u.screen != "home" || u.shown == u.picked()) {
				goto wait // nothing moves
			}
		case m := <-ch:
			switch m := m.(type) {
			case error:
				return nil
			case string:
				if u.press(m, ch) {
					return nil
				}
			case held:
				u.held = int64(m)
			case scanned:
				if m.gen != u.gen {
					break
				}
				u.items[m.key], u.done[m.key] = m.items, true
				u.know(nil)
				if first {
					for _, i := range m.items {
						if i.Risk == Safe && i.Action != nil {
							u.sel[i.ID] = true
						}
					}
				}
				if !u.scanning() {
					first = false
					if !u.demo {
						u.free, _ = disk()
						saveBench(u.bench())
					}
				}
			case explained:
				u.asking = false
				if m.err != nil {
					u.toast = m.err.Error()
				} else {
					u.know(m.about)
					saveAbout(u.about)
				}
			case answered:
				u.asking = false
				if m.err != nil {
					u.toast = m.err.Error()
				} else if len(m.ids) == 0 {
					u.toast = "Nothing on this list fits that. Try other words."
				} else {
					u.sel = map[string]bool{}
					for _, id := range m.ids {
						u.sel[id] = true
					}
					u.back, u.screen, u.scroll = "home", "confirm", 0
				}
				u.text = ""
			case applied:
				u.results = m
				_, cmds := u.chosen()
				if u.demo {
					for id := range u.sel {
						u.gone[id] = true
					}
					u.held = u.moved
				} else if len(cmds) > 0 {
					s.close()
					runCommands(cmds)
					if err := s.open(ch); err != nil {
						return err
					}
				}
				for _, r := range m {
					if !r.OK {
						u.moved -= sizeOf(u.items, r.Name)
					}
				}
				u.moved = max(0, u.moved)
				u.sel, u.screen = map[string]bool{}, "after"
				u.scan(ch)
			case erased:
				u.erased, u.screen = m.err == nil, "after"
				if u.demo {
					u.free, u.held = u.free+u.held, 0
				}
				if m.err != nil {
					u.toast = m.err.Error()
				}
				if u.before.When.IsZero() {
					u.screen = "home"
				}
				u.scan(ch)
			}
		}
	}
}

func sizeOf(items map[string][]Item, name string) int64 {
	for _, l := range items {
		for _, i := range l {
			if i.Name == name && i.Reclaim {
				return i.Size
			}
		}
	}
	return 0
}
