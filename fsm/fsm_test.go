package fsm

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func parse(t *testing.T, s string) *Machine {
	t.Helper()
	m, err := Parse([]byte(s), "t.json")
	if err != nil {
		t.Fatal(err)
	}
	return m
}
func found(m *Machine, title string) string {
	for _, c := range m.Checks {
		if c.Title == title {
			var r []string
			for _, i := range c.Items {
				r = append(r, i.Text)
			}
			return strings.Join(r, ",")
		}
	}
	return ""
}

const broken = `{"id":"T","initialState":"A","endStates":["E","ZZ"],"mystery":1,
"states":[{"type":"SimpleState","id":"A"},{"id":"B"},{"id":"C"},{"id":"D"},
{"id":"E","dossierStatus":"X","entryActions":[{"type":"ChangeDossierStatusV2Action","status":"Y"}]},
{"id":"F"},{"id":"F"},{"type":"ActionState","id":"G"},{"id":"H"}],
"transitions":[{"source":"A","target":"B","event":"x"},{"source":"A","target":"C","event":"x"},
{"source":"B","target":"D","event":"y"},{"source":"D","target":"B","event":"z"},
{"source":"C","target":"E","event":"q"},{"source":"E","target":"C","event":"r"},
{"source":"A","target":"Q","event":"w"},{"source":"A","target":"H","event":"h","actions":[{"type":"SetContextMapAction","variables":{"R":"F"}}]}],
"commonTransitions":[{"sourceList":["C","D"],"target":"E","event":"q"},{"target":"E","event":"none"}]}`

func TestChecks(t *testing.T) {
	m := parse(t, broken)
	for title, want := range map[string]string{
		"Undefined states": "ZZ,Q", "Duplicate state ids": "F", "Unreachable states": "F,G", "Dead ends": "F,G,H",
		"Can never finish": "", "End states with exits": "E", "Ambiguous events": "A", "Own and common transition overlap": "C",
		"Status mismatch": "E", "Action states without actions": "G", "States named in action settings": "F",
		"Transitions without a source": "(no source) → E", "Fields fsmx does not interpret": "root.mystery",
	} {
		if got := found(m, title); got != want {
			t.Errorf("%s: got %q, want %q", title, got, want)
		}
	}
}

func TestCommonTransitionsApplyOnlyToTheirList(t *testing.T) {
	m := parse(t, broken)
	n := map[string]int{}
	for _, s := range m.States {
		for _, x := range s.Out {
			if x.Common {
				n[s.ID]++
			}
		}
	}
	if len(n) != 2 || n["C"] != 1 || n["D"] != 1 {
		t.Fatal(n)
	}
}

func TestLinesAndDescriptions(t *testing.T) {
	b, err := os.ReadFile("../example.json")
	if err != nil {
		t.Fatal(err)
	}
	m := parse(t, string(b))
	lines := strings.Split(string(b), "\n")
	for _, s := range m.States {
		if !strings.Contains(lines[s.Line-1], `"id": "`+s.ID+`"`) {
			t.Errorf("%s is not on line %d", s.ID, s.Line)
		}
	}
	for _, x := range m.Transitions {
		if !strings.Contains(lines[x.Line-1], `"event": "`+x.Evt+`"`) {
			t.Errorf("%s is not on line %d", x.Evt, x.Line)
		}
	}
	for _, x := range m.Transitions {
		if x.Evt == "JOINER_FOUND" {
			want := "From RISK_SCORE_CHECK, event JOINER_FOUND leads to RISK_JOINER_LINK. It runs in order: set JOINER_ROUTER = CONTRACT_LOCK_ROUTER, JOINER_TO_HANDLE = 1; then erase control owner. On entry, RISK_JOINER_LINK then runs: start child machine EXAMPLE_JOINER (delegateControl: false, dossierRelationType: JOINT)."
			if x.Desc != want {
				t.Errorf("got  %s\nwant %s", x.Desc, want)
			}
		}
	}
	if got := found(m, "Unreachable states"); got != "CONTRACT_LOCK_ROUTER" {
		t.Error(got)
	}
	if got := found(m, "Status mismatch"); got != "APPLICATION_KO" {
		t.Error(got)
	}
}

func TestPaths(t *testing.T) {
	m := parse(t, broken)
	p := m.Paths("A", "E", true, 5)
	if len(p) != 2 || strings.Join(p[0], "") != "ACE" || strings.Join(p[1], "") != "ABDE" {
		t.Fatal(p)
	}
	if p := m.Paths("A", "E", false, 5); len(p) != 1 {
		t.Fatal(p)
	}
}

func TestDiffIgnoresOrder(t *testing.T) {
	a := parse(t, `{"states":[{"id":"A","type":"S"},{"id":"B"}],"transitions":[{"source":"A","target":"B","event":"x"},{"source":"B","target":"A","event":"y"}]}`)
	b := parse(t, `{"states":[{"id":"B"},{"type":"S","id":"A"}],"transitions":[{"source":"B","target":"A","event":"y"},{"event":"x","source":"A","target":"B"}]}`)
	if d := Compare(a, b); len(d.States)+len(d.Transitions)+len(d.Top) != 0 {
		t.Fatalf("%+v", d)
	}
	c := parse(t, `{"states":[{"id":"A","type":"T"},{"id":"C"}],"transitions":[{"source":"A","target":"C","event":"x"},{"source":"B","target":"A","event":"y","actions":[{"type":"Q"}]}]}`)
	d := Compare(a, c)
	kinds := map[string]int{}
	for _, x := range d.Transitions {
		kinds[x.Kind]++
	}
	if kinds["add"] != 1 || kinds["del"] != 1 || kinds["chg"] != 1 || d.States[0] != (StateChange{"chg", "A"}) {
		t.Fatalf("%+v", d)
	}
}

func TestBadInput(t *testing.T) {
	for in, want := range map[string]string{"{\n \"a\": 1,\n}": "line 3", "[]": "top level", "{}": "states", `{"states":[1]}`: "must be an object", `{"states":{}}`: "must be a list"} {
		if _, err := Parse([]byte(in), ""); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%q: %v", in, err)
		}
	}
}

func TestSourceIndex(t *testing.T) {
	d := t.TempDir()
	os.WriteFile(filepath.Join(d, "A.java"), []byte("package x;\n\npublic final class SendOtpAction extends Base {}\n"), 0o644)
	os.WriteFile(filepath.Join(d, "B.java"), []byte("@JsonTypeName(\"Renamed\")\nclass Other {}\n"), 0o644)
	idx, err := IndexSource(d)
	if err != nil || !strings.HasSuffix(idx["SendOtpAction"], "A.java:3") || !strings.HasSuffix(idx["Renamed"], "B.java:1") {
		t.Fatal(idx, err)
	}
}
