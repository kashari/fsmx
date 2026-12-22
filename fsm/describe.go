package fsm

import (
	"fmt"
	"sort"
	"strings"
	"unicode"
)

// humanise turns EraseControlOwnerAction into "erase control owner".
func humanise(s string) string {
	s = strings.TrimSuffix(s, "Action")
	var b strings.Builder
	rs := []rune(s)
	for i, r := range rs {
		// A word starts at a capital after a lower-case letter, or at the last capital of an acronym.
		nextLower := i+1 < len(rs) && unicode.IsLower(rs[i+1])
		if i > 0 && unicode.IsUpper(r) && (!unicode.IsUpper(rs[i-1]) || nextLower) {
			b.WriteByte(' ')
		}
		if i+1 < len(rs) && unicode.IsUpper(r) && unicode.IsUpper(rs[i+1]) {
			b.WriteRune(r)
		} else {
			b.WriteRune(unicode.ToLower(r))
		}
	}
	return b.String()
}
func keys(m map[string]any) []string {
	k := make([]string, 0, len(m))
	for x := range m {
		k = append(k, x)
	}
	sort.Strings(k)
	return k
}
func pairs(m map[string]any, sep string) string {
	var p []string
	for _, k := range keys(m) {
		p = append(p, k+sep+str(m[k]))
	}
	return strings.Join(p, ", ")
}

// describeAction words an action from its type and settings only. Unknown types are
// spelled out with their settings; nothing is guessed about what the Java code does.
func describeAction(a Action) string {
	rest := map[string]any{}
	for k, v := range a.Params {
		rest[k] = v
	}
	take := func(k string) string { v := str(rest[k]); delete(rest, k); return v }
	var s string
	switch {
	case a.Name == "SetContextMapAction":
		if vars, ok := a.Params["variables"].(map[string]any); ok {
			delete(rest, "variables")
			s = "set " + pairs(vars, " = ")
		}
	case a.Name == "StartChildAction" && a.Params["productId"] != nil:
		s = "start child machine " + take("productId")
	case strings.HasPrefix(a.Name, "ChangeProductDossierStatus") && a.Params["status"] != nil:
		s = "change product status to " + take("status")
	case strings.HasPrefix(a.Name, "ChangeDossierStatus") && a.Params["status"] != nil:
		s = "change dossier status to " + take("status")
	}
	if s == "" {
		s = humanise(a.Name)
	}
	if len(rest) > 0 {
		s += " (" + pairs(rest, ": ") + ")"
	}
	return s
}
func sentence(as []Action) string {
	var p []string
	for _, a := range as {
		p = append(p, a.Text)
	}
	return strings.Join(p, "; then ")
}
func plural(n int, w string) string {
	if n == 1 {
		return "1 " + w
	}
	return fmt.Sprintf("%d %ss", n, w)
}
func (t *Transition) event() string {
	if t.Evt == "" {
		return "no event"
	}
	return t.Evt
}

func (m *Machine) describe() {
	for _, t := range m.Transitions {
		from := "No source state is listed"
		switch n := len(t.Src); {
		case n == 1:
			from = "From " + t.Src[0]
		case n > 1 && n <= 4:
			from = "From " + strings.Join(t.Src[:n-1], ", ") + " or " + t.Src[n-1]
		case n > 4:
			from = fmt.Sprintf("From any of %d states", n)
		}
		s := from + ", "
		if t.Evt == "" {
			s += "without an event"
		} else {
			s += "event " + t.Evt
		}
		if t.Guard != "" {
			s += ", if " + t.Guard + " allows it,"
		}
		if t.Tgt == "" {
			s += " is handled without changing state."
		} else {
			s += " leads to " + t.Tgt + "."
		}
		if len(t.Acts) > 0 {
			s += " It runs in order: " + sentence(t.Acts) + "."
		}
		if x := m.by[t.Tgt]; x != nil && len(x.Entry) > 0 {
			s += " On entry, " + t.Tgt + " then runs: " + sentence(x.Entry) + "."
		}
		t.Desc = s
	}
	for _, s := range m.States {
		if s.Missing {
			s.Desc = s.ID + " is used in this configuration but never declared in states."
			continue
		}
		kind := map[string]string{"SimpleState": "a simple state", "ActionState": "an action state"}[s.Type]
		if kind == "" {
			kind = "a state"
			if s.Type != "" {
				kind += " of type " + s.Type
			}
		}
		d := s.ID + " is " + kind
		if s.ID == m.Init {
			d += " and the initial state"
		}
		if s.End {
			d += " and an end state"
		}
		d += "."
		if len(s.Entry) > 0 {
			d += " On entry it runs in order: " + sentence(s.Entry) + "."
		}
		if len(s.Exit) > 0 {
			d += " On exit it runs: " + sentence(s.Exit) + "."
		}
		if v := s.Fields["bulletName"]; v != "" {
			d += " Its bullet is " + v + "."
		}
		srcs, tgts := map[string]bool{}, map[string]bool{}
		for _, t := range s.In {
			for _, x := range t.Src {
				srcs[x] = true
			}
		}
		for _, t := range s.Out {
			if t.Tgt != "" {
				tgts[t.Tgt] = true
			}
		}
		if len(srcs) == 0 {
			d += " No transition enters it."
		} else {
			d += " It can be entered from " + plural(len(srcs), "state") + "."
		}
		if len(tgts) == 0 {
			d += " No transition leaves it."
		} else {
			d += " It can lead to " + plural(len(tgts), "state") + "."
		}
		s.Desc = d
	}
}
