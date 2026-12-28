package main

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// bench holds five numbers a cleanup can honestly change. No invented score.
type bench struct {
	When    time.Time `json:"when"`
	Free    int64     `json:"free_bytes"`
	Shell   int64     `json:"terminal_start_ms"`
	Startup int64     `json:"starts_by_itself"`
	Left    int64     `json:"left_running_bytes"`
	Dups    int64     `json:"duplicate_tools"`
}

func benchOf(items map[string][]Item, free int64) bench {
	b := bench{When: time.Now(), Free: free}
	for _, i := range items["startup"] {
		if i.ID != "start:settings" {
			b.Startup++
		}
	}
	for _, i := range items["procs"] {
		if i.Action != nil {
			b.Left += i.Size
		}
	}
	for _, i := range items["clis"] {
		if strings.HasSuffix(i.Metric, "copies") {
			b.Dups++
		}
	}
	for _, i := range items["speed"] {
		if i.ID == "speed:shell" {
			b.Shell = i.N
		}
	}
	return b
}

type measure struct {
	name  string
	get   func(bench) int64
	show  func(int64) string
	noise func(int64) int64 // smaller changes count as "same"
	up    bool              // more is better
}

var measures = []measure{
	{"Free space", func(b bench) int64 { return b.Free }, human, func(int64) int64 { return 1e8 }, true},
	{"Terminal opens in", func(b bench) int64 { return b.Shell }, func(n int64) string { return fmt.Sprintf("%d ms", n) }, func(n int64) int64 { return max(30, n/10) }, false},
	{"Starts by itself", func(b bench) int64 { return b.Startup }, func(n int64) string { return fmt.Sprint(n) }, func(int64) int64 { return 0 }, false},
	{"Left running", func(b bench) int64 { return b.Left }, human, func(int64) int64 { return 5e7 }, false},
	{"Duplicate tools", func(b bench) int64 { return b.Dups }, func(n int64) string { return fmt.Sprint(n) }, func(int64) int64 { return 0 }, false},
}

func (b bench) line() string {
	var out []string
	for _, m := range measures[1:] {
		if v := m.get(b); v > 0 {
			out = append(out, m.name+" "+m.show(v))
		}
	}
	return strings.Join(out, "  ·  ")
}

func compare(a, b bench, w int) []string {
	nw, cw := 20, 11
	if w < 56 {
		nw, cw = 17, 8
	}
	out := []string{muted.p(fit("", nw) + left("before", cw) + left("after", cw))}
	for _, m := range measures {
		x, y := m.get(a), m.get(b)
		if m.name == "Terminal opens in" && (x == 0 || y == 0) {
			continue // could not be measured
		}
		d := y - x
		abs := max(d, -d)
		word, st := "same", muted
		if abs > m.noise(x) {
			sign := "+"
			if d < 0 {
				sign = "−"
			}
			word, st = sign+m.show(abs), good
			if (d > 0) != m.up {
				st = warn
			}
		}
		out = append(out, fit(m.name, nw)+muted.p(left(m.show(x), cw))+bold.p(left(m.show(y), cw))+"  "+st.p(word))
	}
	return out
}

func benchFile() string { return dataDir("bench.json") }

func loadBench() (first bench, ok bool) {
	b, err := os.ReadFile(benchFile())
	return first, err == nil && json.Unmarshal(b, &first) == nil
}

// saveBench keeps the very first measurement: the "before" of this Mac.
func saveBench(b bench) {
	if exists(benchFile()) || os.MkdirAll(dataDir(), 0o700) != nil {
		return
	}
	j, _ := json.Marshal(b)
	os.WriteFile(benchFile(), j, 0o600)
}

// shellStart is the median of five interactive starts, after one warm-up.
func shellStart() (ms int64, ok bool) {
	sh := os.Getenv("SHELL")
	if b := filepath.Base(sh); !exists(sh) || (b != "zsh" && b != "bash" && b != "fish") {
		return 0, false
	}
	var ts []int64
	for i := 0; i < 6; i++ {
		t := time.Now()
		if _, err := run(6*time.Second, sh, "-i", "-c", "exit"); err != nil {
			if _, exited := err.(*exec.ExitError); !exited {
				return 0, false
			}
		}
		if i > 0 {
			ts = append(ts, max(1, time.Since(t).Milliseconds()))
		}
	}
	sort.Slice(ts, func(a, b int) bool { return ts[a] < ts[b] })
	return ts[2], true
}
