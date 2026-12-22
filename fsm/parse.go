// Package fsm models a JSON state machine configuration and answers questions about it.
package fsm

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
)

// Action is one entry of an actions / entryActions array.
type Action struct {
	Name   string         `json:"name"`
	Params map[string]any `json:"params,omitempty"`
	Text   string         `json:"text"`
	Src    string         `json:"src,omitempty"` // file:line, when a source folder is indexed
}

type State struct {
	ID      string            `json:"id"`
	Type    string            `json:"type"`
	Line    int               `json:"line"`
	Missing bool              `json:"missing,omitempty"` // referenced, never declared
	Entry   []Action          `json:"entry"`
	Exit    []Action          `json:"exit"`
	Fields  map[string]string `json:"fields,omitempty"`
	Raw     json.RawMessage   `json:"raw,omitempty"`
	Desc    string            `json:"desc"`
	End     bool              `json:"end,omitempty"`

	Out []*Transition `json:"-"`
	In  []*Transition `json:"-"`
}

type Transition struct {
	I      int             `json:"i"`
	Src    []string        `json:"src"`
	Tgt    string          `json:"tgt,omitempty"` // empty: internal, no state change
	Evt    string          `json:"evt"`
	Guard  string          `json:"guard,omitempty"`
	Type   string          `json:"type"`
	Common bool            `json:"common,omitempty"`
	Acts   []Action        `json:"acts"`
	Line   int             `json:"line"`
	Raw    json.RawMessage `json:"raw"`
	Desc   string          `json:"desc"`
}

// Field is one line of the inventory: every JSON field seen, and whether fsmx understands it.
type Field struct {
	Path  string `json:"path"`
	Count int    `json:"count"`
	Known bool   `json:"known"`
	Lines []int  `json:"lines"`
}

type Machine struct {
	Key         string        `json:"key"`
	ID          string        `json:"id"`
	Version     string        `json:"version"`
	Deprecated  bool          `json:"deprecated"`
	Updated     string        `json:"updated"`
	File        string        `json:"file"`
	Init        string        `json:"init"`
	Ends        []string      `json:"ends"`
	States      []*State      `json:"states"`
	Transitions []*Transition `json:"ts"`
	Checks      []Check       `json:"checks"`
	Fields      []Field       `json:"fields"`

	by   map[string]*State
	dups []item
}

func (m *Machine) State(id string) *State { return m.by[id] }

type element struct {
	raw  json.RawMessage
	line int
}

var known = map[string]string{
	"root":             "version deprecated creationDate updateDate id states transitions commonTransitions initialState endStates",
	"state":            "type id microfrontendBullet bulletName productStatus dossierStatus entryActions exitActions",
	"transition":       "type source target event actions guard guards",
	"commonTransition": "type source sourceList target event actions guard guards",
}

// Parse reads one configuration. It keeps the line of every element and records every field it saw.
func Parse(data []byte, file string) (*Machine, error) {
	data = bytes.TrimPrefix(data, []byte("\xef\xbb\xbf"))
	if !json.Valid(data) {
		var v any
		err := json.Unmarshal(data, &v)
		if se, ok := err.(*json.SyntaxError); ok {
			n := min(int(se.Offset), len(data))
			line := 1 + bytes.Count(data[:n], []byte("\n"))
			return nil, fmt.Errorf("not valid JSON, line %d, column %d: %v", line, n-bytes.LastIndexByte(data[:n], '\n')-1, err)
		}
		return nil, fmt.Errorf("not valid JSON: %v", err)
	}
	sum := sha256.Sum256(append([]byte(file+"\x00"), data...))
	m := &Machine{Key: hex.EncodeToString(sum[:8]), File: file, by: map[string]*State{}, Checks: []Check{}, Ends: []string{}}
	seen := map[string]*Field{}
	note := func(scope, key string, line int) {
		p := scope + "." + key
		f := seen[p]
		if f == nil {
			f = &Field{Path: p, Known: strings.HasPrefix(scope, "action ") || contains(known[scope], key)}
			seen[p] = f
		}
		if f.Count++; len(f.Lines) < 5 {
			f.Lines = append(f.Lines, line)
		}
	}

	// Newline offsets let line lookups stay O(log n).
	var nl []int
	for i, b := range data {
		if b == '\n' {
			nl = append(nl, i)
		}
	}
	lineAt := func(off int) int { return 1 + sort.SearchInts(nl, off) }

	dec := json.NewDecoder(bytes.NewReader(data))
	if t, _ := dec.Token(); t != json.Delim('{') {
		return nil, fmt.Errorf("the top level must be an object with a \"states\" list")
	}
	lists := map[string][]element{}
	root := map[string]json.RawMessage{}
	for dec.More() {
		t, err := dec.Token()
		if err != nil {
			return nil, err
		}
		k := t.(string)
		note("root", k, lineAt(int(dec.InputOffset())-1))
		var raw json.RawMessage
		if err := dec.Decode(&raw); err != nil {
			return nil, err
		}
		start := int(dec.InputOffset()) - len(raw)
		root[k] = raw
		if k != "states" && k != "transitions" && k != "commonTransitions" {
			continue
		}
		if raw[0] != '[' {
			if string(raw) == "null" {
				continue
			}
			return nil, fmt.Errorf("%q must be a list", k)
		}
		d := json.NewDecoder(bytes.NewReader(raw))
		d.Token()
		for d.More() {
			var e json.RawMessage
			if err := d.Decode(&e); err != nil {
				return nil, err
			}
			lists[k] = append(lists[k], element{e, lineAt(start + int(d.InputOffset()) - len(e))})
		}
	}
	if _, ok := root["states"]; !ok {
		return nil, fmt.Errorf("no \"states\" list found")
	}
	m.ID, m.Version, m.Updated, m.Init = text(root["id"]), text(root["version"]), text(root["updateDate"]), text(root["initialState"])
	m.Deprecated = text(root["deprecated"]) == "true"
	if m.ID == "" {
		m.ID = "(no id)"
	}
	if r := root["endStates"]; r != nil {
		var l []any
		if json.Unmarshal(r, &l) != nil {
			return nil, fmt.Errorf("\"endStates\" must be a list")
		}
		for _, v := range l {
			m.Ends = append(m.Ends, str(v))
		}
	}

	actions := func(v any, line int) []Action {
		out := []Action{}
		for _, a := range list(v) {
			o, ok := a.(map[string]any)
			if !ok {
				out = append(out, Action{Name: str(a), Text: humanise(str(a))})
				continue
			}
			ac := Action{Name: str(o["type"]), Params: map[string]any{}}
			if ac.Name == "" {
				ac.Name = "(action without type)"
			}
			for k, p := range o {
				note("action "+ac.Name, k, line)
				if k != "type" {
					ac.Params[k] = p
				}
			}
			ac.Text = describeAction(ac)
			out = append(out, ac)
		}
		return out
	}
	object := func(e element, scope string) (map[string]any, error) {
		d := json.NewDecoder(bytes.NewReader(e.raw))
		d.UseNumber()
		var o map[string]any
		if err := d.Decode(&o); err != nil || o == nil {
			return nil, fmt.Errorf("line %d: every %s must be an object", e.line, scope)
		}
		for k := range o {
			note(scope, k, e.line)
		}
		return o, nil
	}

	for _, e := range lists["states"] {
		o, err := object(e, "state")
		if err != nil {
			return nil, err
		}
		s := &State{ID: str(o["id"]), Type: str(o["type"]), Line: e.line, Raw: e.raw, Entry: actions(o["entryActions"], e.line), Exit: actions(o["exitActions"], e.line), Fields: map[string]string{}}
		for k, v := range o {
			switch k {
			case "id", "type", "entryActions", "exitActions":
			default:
				s.Fields[k] = str(v)
			}
		}
		if s.ID == "" {
			s.ID = fmt.Sprintf("(state without id, line %d)", e.line)
		}
		if m.by[s.ID] != nil {
			m.dups = append(m.dups, item{S: s.ID, Text: s.ID, Sub: fmt.Sprintf("lines %d and %d", m.by[s.ID].Line, e.line)})
			continue
		}
		m.by[s.ID] = s
		m.States = append(m.States, s)
	}
	for _, scope := range []string{"transition", "commonTransition"} {
		for _, e := range lists[scope+"s"] {
			o, err := object(e, scope)
			if err != nil {
				return nil, err
			}
			t := &Transition{I: len(m.Transitions), Type: str(o["type"]), Tgt: str(o["target"]), Evt: str(o["event"]), Common: scope[0] == 'c', Acts: actions(o["actions"], e.line), Line: e.line, Raw: e.raw, Src: []string{}}
			dedupe := map[string]bool{}
			for _, s := range append(list(o["source"]), list(o["sourceList"])...) {
				if id := str(s); id != "" && !dedupe[id] {
					dedupe[id] = true
					t.Src = append(t.Src, id)
				}
			}
			var g []string
			for _, k := range []string{"guard", "guards"} {
				for _, v := range list(o[k]) {
					g = append(g, guardName(v))
				}
			}
			t.Guard = strings.Join(g, " and ")
			m.Transitions = append(m.Transitions, t)
		}
	}
	m.link()
	for _, f := range seen {
		m.Fields = append(m.Fields, *f)
	}
	sort.Slice(m.Fields, func(i, j int) bool { return m.Fields[i].Path < m.Fields[j].Path })
	m.describe()
	m.check()
	return m, nil
}

// link connects states and transitions, adding placeholders for undeclared ids.
func (m *Machine) link() {
	need := func(id string) *State {
		if m.by[id] == nil {
			s := &State{ID: id, Missing: true, Entry: []Action{}, Exit: []Action{}}
			m.by[id] = s
			m.States = append(m.States, s)
		}
		return m.by[id]
	}
	if m.Init != "" {
		need(m.Init)
	}
	for _, e := range m.Ends {
		need(e).End = true
	}
	for _, t := range m.Transitions {
		for _, s := range t.Src {
			x := need(s)
			x.Out = append(x.Out, t)
		}
		if t.Tgt != "" {
			x := need(t.Tgt)
			x.In = append(x.In, t)
		}
	}
}

func contains(words, w string) bool {
	for _, x := range strings.Fields(words) {
		if x == w {
			return true
		}
	}
	return false
}
func list(v any) []any {
	switch x := v.(type) {
	case nil:
		return nil
	case []any:
		return x
	}
	return []any{v}
}
func text(r json.RawMessage) string {
	if r == nil {
		return ""
	}
	d := json.NewDecoder(bytes.NewReader(r))
	d.UseNumber()
	var v any
	d.Decode(&v)
	return str(v)
}
func str(v any) string {
	switch x := v.(type) {
	case nil:
		return ""
	case string:
		return x
	case json.Number:
		return x.String()
	case bool:
		return fmt.Sprint(x)
	}
	b, _ := json.Marshal(v)
	return string(b)
}
func guardName(v any) string {
	if o, ok := v.(map[string]any); ok {
		n := str(o["type"])
		p := map[string]any{}
		for k, x := range o {
			if k != "type" {
				p[k] = x
			}
		}
		if n == "" || len(p) > 0 {
			return strings.TrimSpace(n + " " + str(p))
		}
		return n
	}
	return str(v)
}
