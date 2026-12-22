package fsm

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"
)

// Next lists distinct targets of a state in file order.
func (m *Machine) Next(id string, common bool) (r []string) {
	s := m.by[id]
	if s == nil {
		return
	}
	seen := map[string]bool{id: true}
	for _, t := range s.Out {
		if t.Tgt != "" && !seen[t.Tgt] && (common || !t.Common) {
			seen[t.Tgt] = true
			r = append(r, t.Tgt)
		}
	}
	return
}

// Paths returns up to k simple routes, shortest first. States that cannot reach the goal are pruned.
func (m *Machine) Paths(from, to string, common bool, k int) [][]string {
	out := [][]string{}
	if m.by[from] == nil || m.by[to] == nil {
		return out
	}
	useful := m.Walk(true, to)
	type step struct {
		id   string
		prev *step
	}
	count := map[string]int{}
	q := []*step{{id: from}}
	for i := 0; i < len(q) && i < 200000 && len(out) < k; i++ {
		s := q[i]
		if count[s.id]++; count[s.id] > k {
			continue
		}
		if s.id == to {
			var p []string
			for x := s; x != nil; x = x.prev {
				p = append([]string{x.id}, p...)
			}
			out = append(out, p)
			continue
		}
	next:
		for _, n := range m.Next(s.id, common) {
			if !useful[n] {
				continue
			}
			for x := s; x != nil; x = x.prev {
				if x.id == n {
					continue next
				}
			}
			q = append(q, &step{n, s})
		}
	}
	return out
}

type StateChange struct {
	Kind string `json:"k"` // add, del, chg
	ID   string `json:"id"`
}
type TransitionChange struct {
	Kind string `json:"k"`
	New  int    `json:"n"` // index in the newer machine, -1 when removed
	Old  int    `json:"o"` // index in the older machine, -1 when added
}
type Diff struct {
	Top         []string           `json:"top"`
	States      []StateChange      `json:"states"`
	Transitions []TransitionChange `json:"ts"`
}

func canon(r json.RawMessage) string {
	d := json.NewDecoder(bytes.NewReader(r))
	d.UseNumber()
	var v any
	d.Decode(&v)
	b, _ := json.Marshal(v) // maps marshal with sorted keys
	return string(b)
}

// Compare lists what changed from a to b, ignoring key order and whitespace.
func Compare(a, b *Machine) Diff {
	d := Diff{Top: []string{}, States: []StateChange{}, Transitions: []TransitionChange{}}
	if a.ID != b.ID {
		d.Top = append(d.Top, fmt.Sprintf("Different machines: %s and %s", a.ID, b.ID))
	}
	if a.Init != b.Init {
		d.Top = append(d.Top, fmt.Sprintf("Initial state: %s → %s", a.Init, b.Init))
	}
	if a.Deprecated != b.Deprecated {
		d.Top = append(d.Top, fmt.Sprintf("Deprecated: %v → %v", a.Deprecated, b.Deprecated))
	}
	for _, s := range b.States {
		o := a.by[s.ID]
		switch {
		case o == nil || o.Missing && !s.Missing:
			d.States = append(d.States, StateChange{"add", s.ID})
		case o.End != s.End || canon(o.Raw) != canon(s.Raw):
			d.States = append(d.States, StateChange{"chg", s.ID})
		}
	}
	for _, s := range a.States {
		if o := b.by[s.ID]; o == nil {
			d.States = append(d.States, StateChange{"del", s.ID})
		}
	}
	// Match exact copies first, then by identity, so that reordering is never a change.
	ident := func(t *Transition) string {
		src := strings.Join(t.Src, ",")
		if t.Common {
			src = "*"
		}
		return strings.Join([]string{src, t.Evt, t.Tgt, t.Guard}, "\x00")
	}
	used, matched := map[int]bool{}, map[int]bool{}
	for pass, key := range []func(*Transition) string{func(t *Transition) string { return fmt.Sprint(t.Common) + canon(t.Raw) }, ident} {
		idx := map[string][]int{}
		for _, t := range a.Transitions {
			if !used[t.I] {
				idx[key(t)] = append(idx[key(t)], t.I)
			}
		}
		for _, t := range b.Transitions {
			k := key(t)
			if l := idx[k]; !matched[t.I] && len(l) > 0 {
				used[l[0]], matched[t.I] = true, true
				idx[k] = l[1:]
				if pass == 1 {
					d.Transitions = append(d.Transitions, TransitionChange{"chg", t.I, l[0]})
				}
			}
		}
	}
	for _, t := range b.Transitions {
		if !matched[t.I] {
			d.Transitions = append(d.Transitions, TransitionChange{"add", t.I, -1})
		}
	}
	for _, t := range a.Transitions {
		if !used[t.I] {
			d.Transitions = append(d.Transitions, TransitionChange{"del", -1, t.I})
		}
	}
	return d
}

// Mermaid exports the whole machine as a state diagram.
func (m *Machine) Mermaid() string {
	var b strings.Builder
	b.WriteString("stateDiagram-v2\n")
	ids := map[string]string{}
	for i, s := range m.States {
		ids[s.ID] = fmt.Sprintf("s%d", i)
		fmt.Fprintf(&b, "  state \"%s\" as s%d\n", strings.ReplaceAll(s.ID, `"`, "'"), i)
	}
	if m.Init != "" {
		fmt.Fprintf(&b, "  [*] --> %s\n", ids[m.Init])
	}
	clean := strings.NewReplacer(":", " ", ";", " ", "\n", " ")
	for _, t := range m.Transitions {
		for _, s := range t.Src {
			to := t.Tgt
			if to == "" {
				to = s
			}
			fmt.Fprintf(&b, "  %s --> %s: %s\n", ids[s], ids[to], clean.Replace(t.event()))
		}
	}
	for _, e := range m.Ends {
		fmt.Fprintf(&b, "  %s --> [*]\n", ids[e])
	}
	return b.String()
}
