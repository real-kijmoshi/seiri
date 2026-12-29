// seiri shows what is on your Mac, why it is there, and whether you still need it.
package main

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
)

const version = "0.4.3"

const usage = `seiri ` + version + `  a clean computer in one key

  seiri            open the app
  seiri demo       open it with made-up data, touches nothing
  seiri scan       print the findings (--json for machines)
  seiri bench      measure now and compare with your first run
  seiri undo       put the last batch back
  seiri purge      delete what is set aside, for good and get the space back

Scanning changes nothing. Clearing sets files aside in ~/.seiri/held.
`

// ownHome: root on a server cleaning /root is fine. Root in someone else's
// home (sudo on a Mac) would leave files behind that they cannot touch.
func ownHome() bool {
	fi, err := os.Stat(home)
	if err != nil {
		return false
	}
	st, ok := fi.Sys().(*syscall.Stat_t)
	return ok && int(st.Uid) == os.Geteuid()
}

func die(err error) {
	fmt.Fprintln(os.Stderr, "seiri:", err)
	os.Exit(1)
}

func main() {
	cmd := ""
	if len(os.Args) > 1 {
		cmd = os.Args[1]
	}
	if home == "" {
		die(fmt.Errorf("cannot find your home folder"))
	}
	if os.Geteuid() == 0 && !ownHome() && !strings.Contains(" help version ", " "+cmd+" ") {
		die(fmt.Errorf("run it as yourself, not with sudo"))
	}
	adopt()
	switch cmd {
	case "", "demo", "--demo":
		if !isTTY(os.Stdin) || !isTTY(os.Stdout) {
			die(fmt.Errorf("needs a terminal; for scripts use: seiri scan --json"))
		}
		if err := runUI(cmd != ""); err != nil {
			die(err)
		}
	case "scan":
		scanCmd(len(os.Args) > 2 && os.Args[2] == "--json")
	case "bench":
		all, m := scanAll(), map[string][]Item{}
		for i, s := range sections {
			m[s.Key] = all[i]
		}
		free, _ := disk()
		now := benchOf(m, free)
		first, ok := loadBench()
		if !ok {
			saveBench(now)
			first = now
			fmt.Println("First run, saved as your before.")
		} else {
			fmt.Println("Compared with " + first.When.Format("2 Jan 2006 15:04") + ".")
		}
		fmt.Println(strings.Join(compare(first, now, 80), "\n"))
	case "undo":
		res, err := undo()
		if err != nil {
			die(err)
		}
		for _, r := range res {
			m := "✓"
			if !r.OK {
				m = "✗"
			}
			fmt.Printf("%s %s  %s\n", m, clean(r.Name), clean(r.Msg))
		}
	case "purge":
		purgeCmd()
	case "version", "--version", "-v":
		fmt.Println(version)
	case "help", "--help", "-h":
		fmt.Print(usage)
	default:
		fmt.Fprint(os.Stderr, usage)
		os.Exit(2)
	}
}

// adopt takes over the data folder from when seiri was called tidy.
func adopt() {
	if old := inHome(".tidy"); exists(old) && !exists(dataDir()) {
		if os.Rename(old, dataDir()) == nil {
			os.Rename(dataDir("quarantine"), dataDir("held"))
		}
	}
}

func scanAll() [][]Item {
	all := make([][]Item, len(sections))
	var wg sync.WaitGroup
	for i, s := range sections {
		wg.Add(1)
		go func(i int, s Section) { defer wg.Done(); all[i] = s.Scan() }(i, s)
	}
	wg.Wait()
	return all
}

func scanCmd(asJSON bool) {
	all := scanAll()
	if asJSON {
		m := map[string][]Item{}
		for i, s := range sections {
			m[s.Key] = all[i]
		}
		e := json.NewEncoder(os.Stdout)
		e.SetIndent("", "  ")
		e.SetEscapeHTML(false)
		e.Encode(m)
		return
	}
	for i, s := range sections {
		fmt.Printf("\n%s\n", s.Title)
		for _, it := range all[i] {
			if it.Risk == Info {
				continue
			}
			met := it.Metric
			if met == "" && it.Size > 0 {
				met = human(it.Size)
			}
			fmt.Printf("  %-6s %11s  %s  %s\n", it.Risk, met, clean(it.Name), clean(it.Detail))
		}
	}
}

func purgeCmd() {
	q := dataDir("held")
	es, _ := os.ReadDir(q)
	if len(es) == 0 {
		fmt.Println("Nothing is set aside.")
		return
	}
	for _, e := range es {
		fmt.Printf("  %s  %s\n", e.Name(), human(du(filepath.Join(q, e.Name()))))
	}
	fmt.Printf("This deletes %s for good. There is no undo after it.\nType delete to continue: ", human(du(q)))
	l, _ := bufio.NewReader(os.Stdin).ReadString('\n')
	if strings.TrimSpace(l) != "delete" {
		fmt.Println("Kept everything.")
		return
	}
	if err := purge(); err != nil {
		die(err)
	}
	fmt.Println("Done.")
}
