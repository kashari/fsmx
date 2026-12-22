// fsmx explores, checks and explains JSON state machine configurations.
package main

import (
	"flag"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"time"

	"fsmx/fsm"
)

const usage = `fsmx: explore, check and explain state machine configurations

  fsmx [serve] [flags] [file or folder ...]   open the explorer in your browser
      -addr 127.0.0.1:7878   address to listen on (loopback or 192.168.x.x)
      -src  DIR              index Java/Kotlin sources, to link actions to classes
      -no-open               do not open a browser
  fsmx check [-strict] FILE ...               report problems; exits 1 on errors
                                              (-strict: also on warnings)
  fsmx describe FILE [STATE]                  explain a state, or the whole machine
  fsmx path FILE FROM TO                      list routes between two states
  fsmx diff OLD NEW                           list what changed
  fsmx fields FILE                            list every JSON field and its use
  fsmx mermaid FILE                           export as a Mermaid diagram
`

func die(code int, f string, a ...any) {
	fmt.Fprintf(os.Stderr, f+"\n", a...)
	os.Exit(code)
}
func load(p string) *fsm.Machine {
	b, err := os.ReadFile(p)
	if err != nil {
		die(2, "%v", err)
	}
	m, err := fsm.Parse(b, p)
	if err != nil {
		die(2, "%s: %v", p, err)
	}
	return m
}

func main() {
	args := os.Args[1:]
	cmd := "serve"
	if len(args) > 0 {
		switch args[0] {
		case "serve", "check", "describe", "path", "diff", "fields", "mermaid":
			cmd, args = args[0], args[1:]
		case "help", "-h", "--help":
			fmt.Print(usage)
			return
		}
	}
	fl := flag.NewFlagSet(cmd, flag.ExitOnError)
	fl.Usage = func() { fmt.Fprint(os.Stderr, usage) }
	addr := fl.String("addr", "127.0.0.1:7878", "")
	src := fl.String("src", "", "")
	noOpen := fl.Bool("no-open", false, "")
	strict := fl.Bool("strict", false, "")
	fl.Parse(args)
	args = fl.Args()
	need := func(lo, hi int) {
		if len(args) < lo || len(args) > hi {
			fmt.Fprint(os.Stderr, usage)
			os.Exit(2)
		}
	}
	switch cmd {
	case "serve":
		serve(args, *addr, *src, !*noOpen)
	case "check":
		need(1, 1<<20)
		bad := false
		for _, p := range args {
			m := load(p)
			fmt.Printf("%s  %s version %s: %d states, %d transitions\n", p, m.ID, m.Version, len(m.States), len(m.Transitions))
			for _, c := range m.Checks {
				fmt.Printf("\n%s  %s (%d)\n  %s\n", [...]string{"INFO ", "WARN ", "ERROR"}[c.Level], c.Title, len(c.Items), c.Why)
				for _, i := range c.Items {
					fmt.Printf("  - %s", i.Text)
					if i.Sub != "" {
						fmt.Printf("  [%s]", i.Sub)
					}
					fmt.Println()
				}
				bad = bad || c.Level == 2 || *strict && c.Level == 1
			}
			fmt.Println()
		}
		if bad {
			os.Exit(1)
		}
	case "describe":
		need(1, 2)
		m := load(args[0])
		one := func(s *fsm.State) {
			fmt.Println(s.Desc)
			for _, t := range s.Out {
				fmt.Println("  - " + t.Desc)
			}
			fmt.Println()
		}
		if len(args) == 2 {
			s := m.State(args[1])
			if s == nil {
				die(2, "no state named %s", args[1])
			}
			one(s)
			return
		}
		for _, s := range m.States {
			one(s)
		}
	case "path":
		need(3, 3)
		m := load(args[0])
		for _, s := range args[1:] {
			if m.State(s) == nil {
				die(2, "no state named %s", s)
			}
		}
		ps := m.Paths(args[1], args[2], true, 9)
		if len(ps) == 0 {
			die(1, "no configured route from %s to %s", args[1], args[2])
		}
		for i, p := range ps {
			fmt.Printf("Route %d, %d steps\n  %s\n", i+1, len(p)-1, strings.Join(p, "\n  → "))
		}
	case "diff":
		need(2, 2)
		a, b := load(args[0]), load(args[1])
		d := fsm.Compare(a, b)
		sign := map[string]string{"add": "+", "del": "-", "chg": "~"}
		fmt.Printf("%s version %s → %s\n", b.ID, a.Version, b.Version)
		for _, t := range d.Top {
			fmt.Println("~", t)
		}
		for _, s := range d.States {
			fmt.Println(sign[s.Kind], "state", s.ID)
		}
		for _, t := range d.Transitions {
			x := b
			i := t.New
			if i < 0 {
				x, i = a, t.Old
			}
			fmt.Println(sign[t.Kind], x.Transitions[i].Desc)
		}
		if len(d.Top)+len(d.States)+len(d.Transitions) == 0 {
			fmt.Println("no differences")
		}
	case "fields":
		need(1, 1)
		for _, f := range load(args[0]).Fields {
			use := "used"
			if !f.Known {
				use = "NOT INTERPRETED"
			}
			fmt.Printf("%6d  %-60s %s\n", f.Count, f.Path, use)
		}
	case "mermaid":
		need(1, 1)
		fmt.Print(load(args[0]).Mermaid())
	}
}

func serve(paths []string, addr, src string, open bool) {
	if !local(addr) {
		die(2, "fsmx only listens on loopback or a 192.168.x.x address, such as 127.0.0.1:7878 or 192.168.1.20:7878")
	}
	s := newServer(paths)
	for _, p := range paths {
		if _, err := os.Stat(p); err != nil {
			die(2, "%v", err)
		}
	}
	if src != "" {
		idx, err := fsm.IndexSource(src)
		if err != nil {
			die(2, "%v", err)
		}
		s.store.SetSource(idx)
		fmt.Printf("Indexed %d classes\n", len(idx))
	}
	if len(paths) == 0 {
		if err := s.store.ShowSample(example); err != nil {
			die(2, "%v", err)
		}
	}
	s.scan()
	for p, e := range s.store.Errors() {
		fmt.Fprintf(os.Stderr, "%s: %s\n", p, e)
	}
	l, err := net.Listen("tcp", addr)
	if err != nil {
		// The usual port is taken: any free one will do.
		host, _, _ := net.SplitHostPort(addr)
		if l, err = net.Listen("tcp", net.JoinHostPort(host, "0")); err != nil {
			die(2, "%v", err)
		}
	}
	u := "http://" + l.Addr().String()
	fmt.Println("fsmx is running at", u, "(Ctrl+C stops it)")
	if open {
		var c *exec.Cmd
		switch runtime.GOOS {
		case "windows":
			c = exec.Command("rundll32", "url.dll,FileProtocolHandler", u)
		case "darwin":
			c = exec.Command("open", u)
		default:
			c = exec.Command("xdg-open", u)
		}
		if c.Start() == nil {
			go c.Wait()
		}
	}
	h := &http.Server{Handler: s.handler(), ReadHeaderTimeout: 10 * time.Second}
	die(1, "%v", h.Serve(l))
}
