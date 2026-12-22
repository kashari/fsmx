package fsm

import (
	"fmt"
	"sort"
	"strings"
)

type item struct {
	S    string `json:"s,omitempty"` // state id
	T    *int   `json:"t,omitempty"` // transition index
	Text string `json:"text"`
	Sub  string `json:"sub,omitempty"`
}

// Check is one group of findings. Level 2 is an error, 1 a warning, 0 information.
type Check struct {
	Level int    `json:"lv"`
	Title string `json:"title"`
	Why   string `json:"why"`
	Items []item `json:"items"`
}

func (t *Transition) short() string {
	src := strings.Join(t.Src[:min(3, len(t.Src))], ", ")
	if len(t.Src) > 3 {
		src += fmt.Sprintf(" +%d", len(t.Src)-3)
	}
	if src == "" {
		src = "(no source)"
	}
	tgt := t.Tgt
	if tgt == "" {
		tgt = "(internal)"
	}
	return src + " → " + tgt
}

// Walk returns every state reachable from the seeds, forwards or backwards.
func (m *Machine) Walk(back bool, seeds ...string) map[string]bool {
	seen := map[string]bool{}
	for _, s := range seeds {
		seen[s] = true
	}
	for q := seeds; len(q) > 0; {
		id := q[len(q)-1]
		q = q[:len(q)-1]
		s := m.by[id]
		if s == nil {
			continue
		}
		var next []string
		if back {
			for _, t := range s.In {
				next = append(next, t.Src...)
			}
		} else {
			for _, t := range s.Out {
				if t.Tgt != "" {
					next = append(next, t.Tgt)
				}
			}
		}
		for _, n := range next {
			if !seen[n] {
				seen[n] = true
				q = append(q, n)
			}
		}
	}
	return seen
}

// eachValue visits every string inside an action's settings.
func eachValue(path string, v any, f func(path, val string)) {
	switch x := v.(type) {
	case string:
		f(path, x)
	case map[string]any:
		for _, k := range keys(x) {
			eachValue(path+"."+k, x[k], f)
		}
	case []any:
		for _, y := range x {
			eachValue(path, y, f)
		}
	}
}

func (m *Machine) check() {
	add := func(lv int, title, why string, it []item) {
		if len(it) > 0 {
			m.Checks = append(m.Checks, Check{lv, title, why, it})
		}
	}
	pick := func(f func(*State) bool) (r []item) {
		for _, s := range m.States {
			if f(s) {
				r = append(r, item{S: s.ID, Text: s.ID})
			}
		}
		return
	}
	tr := func(t *Transition, sub string) item { i := t.I; return item{T: &i, Text: t.short(), Sub: sub} }

	// State ids that appear inside action settings: likely routed to by code, so worth knowing.
	named := map[string]string{}
	var namedItems []item
	scan := func(as []Action, where string) {
		for _, a := range as {
			for _, k := range keys(a.Params) {
				eachValue(k, a.Params[k], func(p, v string) {
					if s := m.by[v]; s != nil && !s.Missing && named[v] == "" {
						named[v] = a.Name + " " + p + ", " + where
						namedItems = append(namedItems, item{S: v, Text: v, Sub: named[v]})
					}
				})
			}
		}
	}
	for _, s := range m.States {
		scan(s.Entry, "on entry to "+s.ID)
		scan(s.Exit, "on exit from "+s.ID)
	}
	for _, t := range m.Transitions {
		scan(t.Acts, "on "+t.event())
	}

	var undef []item
	for _, s := range m.States {
		if s.Missing {
			sub := "listed as the initial state"
			if s.End {
				sub = "listed in endStates"
			}
			if n := len(s.In) + len(s.Out); n > 0 {
				sub = "used by " + plural(n, "transition")
				l := append(append([]*Transition{}, s.In...), s.Out...)
				sub += fmt.Sprintf(", first on line %d", l[0].Line)
			}
			undef = append(undef, item{S: s.ID, Text: s.ID, Sub: sub})
		}
	}
	add(2, "Undefined states", "Used by a transition, initialState or endStates, but missing from states.", undef)
	add(2, "Duplicate state ids", "Only the first definition is used here.", m.dups)
	var nosrc, noact []item
	for _, t := range m.Transitions {
		if len(t.Src) == 0 {
			nosrc = append(nosrc, tr(t, fmt.Sprintf("line %d", t.Line)))
		}
	}
	for _, s := range m.States {
		if s.Type == "ActionState" && len(s.Entry)+len(s.Exit) == 0 {
			noact = append(noact, item{S: s.ID, Text: s.ID})
		}
	}
	add(2, "Transitions without a source", "They can’t be placed on the graph and are not applied to any state.", nosrc)

	hasOut := func(s *State) bool {
		for _, t := range s.Out {
			if t.Tgt != "" && t.Tgt != s.ID {
				return true
			}
		}
		return false
	}
	if m.Init == "" {
		m.Checks = append(m.Checks, Check{2, "No initial state", "Reachability can’t be checked without one.", []item{}})
	} else {
		seen := m.Walk(false, m.Init)
		un := pick(func(s *State) bool { return !s.Missing && !seen[s.ID] })
		for i := range un {
			if w := named[un[i].S]; w != "" {
				un[i].Sub = "but named in " + w
			}
		}
		add(1, "Unreachable states", "No configured path from the initial state. Java code may still enter them.", un)
	}
	add(1, "Dead ends", "Nothing leaves these states, and they are not in endStates.", pick(func(s *State) bool { return !s.Missing && !s.End && !hasOut(s) }))
	if len(m.Ends) > 0 {
		ok := m.Walk(true, m.Ends...)
		add(1, "Can never finish", "These states have exits, but none leads to an end state.", pick(func(s *State) bool { return !s.Missing && !ok[s.ID] && hasOut(s) }))
	}
	add(1, "End states with exits", "Listed in endStates but still have outgoing transitions.", pick(func(s *State) bool { return s.End && hasOut(s) }))

	var amb, over []item
	for _, s := range m.States {
		type grp struct{ own, com []*Transition }
		by := map[string]*grp{}
		for _, t := range s.Out {
			if t.Guard != "" {
				continue
			}
			g := by[t.Evt]
			if g == nil {
				g = &grp{}
				by[t.Evt] = g
			}
			if t.Common {
				g.com = append(g.com, t)
			} else {
				g.own = append(g.own, t)
			}
		}
		evs := make([]string, 0, len(by))
		for e := range by {
			evs = append(evs, e)
		}
		sort.Strings(evs)
		for _, e := range evs {
			g := by[e]
			n := e
			if n == "" {
				n = "no event"
			}
			if len(g.own) > 1 || len(g.com) > 1 {
				var l []string
				for _, t := range append(append([]*Transition{}, g.own...), g.com...) {
					l = append(l, fmt.Sprint(t.Line))
				}
				amb = append(amb, item{S: s.ID, Text: s.ID, Sub: n + ", lines " + strings.Join(l, ", ")})
			} else if len(g.own) == 1 && len(g.com) == 1 {
				over = append(over, item{S: s.ID, Text: s.ID, Sub: fmt.Sprintf("%s, own on line %d, common on line %d", n, g.own[0].Line, g.com[0].Line)})
			}
		}
	}
	add(1, "Ambiguous events", "Several unguarded transitions share a source and event, so which one runs depends on the engine.", amb)
	add(1, "Own and common transition overlap", "A state and a common transition both handle the same event. Confirm which one your engine prefers.", over)

	var st []item
	for _, s := range m.States {
		for field, prefix := range map[string]string{"dossierStatus": "ChangeDossierStatus", "productStatus": "ChangeProductDossierStatus"} {
			want, last := s.Fields[field], ""
			for _, a := range s.Entry {
				if strings.HasPrefix(a.Name, prefix) && a.Params["status"] != nil {
					last = str(a.Params["status"])
				}
			}
			if want != "" && last != "" && want != last {
				st = append(st, item{S: s.ID, Text: s.ID, Sub: fmt.Sprintf("%s is %s, but entry sets %s", field, want, last)})
			}
		}
	}
	sort.SliceStable(st, func(i, j int) bool { return st[i].Text < st[j].Text })
	add(1, "Status mismatch", "The state declares one status, but its entry action sets another.", st)
	add(0, "Action states without actions", "Typed ActionState, but no entry or exit actions are listed.", noact)
	add(0, "States named in action settings", "A setting holds this state’s id, so code may route here without a transition.", namedItems)
	var unk []item
	for _, f := range m.Fields {
		if !f.Known {
			unk = append(unk, item{Text: f.Path, Sub: fmt.Sprintf("%s, first on line %d", plural(f.Count, "time"), f.Lines[0])})
		}
	}
	add(0, "Fields fsmx does not interpret", "They are kept and shown in the JSON, but have no effect on the analysis.", unk)
	sort.SliceStable(m.Checks, func(i, j int) bool { return m.Checks[i].Level > m.Checks[j].Level })
}
