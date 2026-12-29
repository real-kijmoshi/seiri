package main

import (
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"strings"
)

// A tiny terminal layer, so seiri needs no third-party code at all.

var noColor = os.Getenv("NO_COLOR") != "" || !isTTY(os.Stdout)

type style string

// 256-colour codes read well on both dark and light terminals.
const (
	plain  style = ""
	bold   style = "1"
	muted  style = "38;5;245"
	accent style = "38;5;203" // the red tag: what goes, and where you are
	accB   style = "1;38;5;203"
	good   style = "38;5;71"  // safe
	warn   style = "38;5;172" // check
	bad    style = "38;5;167" // failed
	rule   style = "38;5;240" //
	cursor style = "48;5;239;38;5;231;1"
)

// Everything tagged is red. Untagged tiles show their group: could go, or apps.
var faint = map[string]style{"junk": "38;5;180", "projects": "38;5;144", "spaces": "38;5;216", "apps": "38;5;67"}
var riskStyle = map[Risk]style{Safe: good, Check: warn, Info: muted}
var riskWord = map[Risk]string{Safe: "safe", Check: "look first", Info: "just so you know"}

func (s style) p(t string) string {
	if noColor {
		if s == cursor {
			return "\x1b[7m" + t + "\x1b[0m"
		}
		return t
	}
	if s == "" || t == "" {
		return t
	}
	return "\x1b[" + string(s) + "m" + t + "\x1b[0m"
}

func rw(r rune) int {
	switch {
	case r < 32 || r == 0x200d || (r >= 0x300 && r <= 0x36f) || (r >= 0xfe00 && r <= 0xfe0f):
		return 0
	case r >= 0x1100 && (r <= 0x115f || (r >= 0x2e80 && r <= 0xa4cf) || (r >= 0xac00 && r <= 0xd7a3) || (r >= 0xf900 && r <= 0xfaff) ||
		(r >= 0xfe30 && r <= 0xfe6f) || (r >= 0xff00 && r <= 0xff60) || (r >= 0xffe0 && r <= 0xffe6) || (r >= 0x1f300 && r <= 0x1faff) || (r >= 0x20000 && r <= 0x3fffd)):
		return 2
	}
	return 1
}

func sw(s string) (n int) {
	for _, r := range s {
		n += rw(r)
	}
	return
}

// fit cuts or pads plain text to exactly w cells.
func fit(s string, w int) string {
	if w <= 0 {
		return ""
	}
	s = clean(s)
	n := sw(s)
	if n <= w {
		return s + strings.Repeat(" ", w-n)
	}
	var b strings.Builder
	n = 0
	for _, r := range s {
		if n+rw(r) > w-1 {
			break
		}
		b.WriteRune(r)
		n += rw(r)
	}
	return b.String() + "…" + strings.Repeat(" ", w-n-1)
}

func left(s string, w int) string { // right-aligned
	if d := w - sw(s); d > 0 {
		return strings.Repeat(" ", d) + s
	}
	return fit(s, w)
}

func wrap(s string, w int) (out []string) {
	line := ""
	for _, f := range strings.Fields(s) {
		if line != "" && sw(line)+1+sw(f) > w {
			out = append(out, line)
			line = f
		} else if line == "" {
			line = f
		} else {
			line += " " + f
		}
	}
	if line != "" {
		out = append(out, line)
	}
	return
}

// human matches Finder: 1 GB is 1000 MB.
func human(n int64) string {
	f, u := float64(n), 0
	units := []string{"B", "KB", "MB", "GB", "TB"}
	for f >= 999.5 && u < 4 {
		f, u = f/1000, u+1
	}
	if u < 3 || f >= 99.95 {
		return fmt.Sprintf("%.0f %s", f, units[u])
	}
	return fmt.Sprintf("%.1f %s", f, units[u])
}

func stty(args ...string) (string, error) {
	c := exec.Command("stty", args...)
	c.Stdin = os.Stdin
	b, err := c.Output()
	return strings.TrimSpace(string(b)), err
}

func termSize() (int, int) {
	s, _ := stty("size")
	f := strings.Fields(s)
	if len(f) == 2 {
		h, _ := strconv.Atoi(f[0])
		w, _ := strconv.Atoi(f[1])
		if w > 0 && h > 0 {
			return w, h
		}
	}
	return 80, 24
}

func isTTY(f *os.File) bool {
	fi, err := f.Stat()
	return err == nil && fi.Mode()&os.ModeCharDevice != 0
}

// keys turns raw input into names.
func keys(b []byte) (out []string) {
	seq := map[string]string{"[A": "up", "[B": "down", "[C": "right", "[D": "left", "OA": "up", "OB": "down", "OC": "right", "OD": "left",
		"[5~": "pgup", "[6~": "pgdn", "[H": "home", "[F": "end", "[1~": "home", "[4~": "end", "[Z": "backtab"}
	s := string(b)
	for s != "" {
		if s[0] == 27 {
			hit := false
			for k, v := range seq {
				if strings.HasPrefix(s[1:], k) {
					out, s, hit = append(out, v), s[1+len(k):], true
					break
				}
			}
			if hit {
				continue
			}
			if len(s) > 1 && (s[1] == '[' || s[1] == 'O') { // unknown sequence: swallow it
				i := 2
				for i < len(s) && (s[i] < 0x40 || s[i] > 0x7e) {
					i++
				}
				s = s[min(i+1, len(s)):]
				continue
			}
			out, s = append(out, "esc"), s[1:]
			continue
		}
		r := []rune(s)[0]
		s = s[len(string(r)):]
		switch r {
		case 3:
			out = append(out, "ctrl-c")
		case 9:
			out = append(out, "tab")
		case 10, 13:
			out = append(out, "enter")
		case 127, 8:
			out = append(out, "backspace")
		default:
			if r >= 32 {
				out = append(out, string(r))
			}
		}
	}
	return
}
