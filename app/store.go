// Package app holds the loaded configurations and answers the browser's /api requests.
// The local server (package main) and the WebAssembly build (cmd/fsmx-wasm) share it,
// so both give the page exactly the same answers.
package app

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"sort"
	"sync"

	elk "github.com/d2lang/elk-go"

	"fsmx/fsm"
)

// SampleFile is the file name the built-in example is parsed under; the page relies on it.
const SampleFile = "example.json"

type Store struct {
	mu     sync.Mutex
	src    map[string]string
	byKey  map[string]*fsm.Machine // everything the browser may still refer to
	order  []string
	files  map[string]string // path -> machine key; empty when the file is not a state machine
	errs   map[string]string
	stamp  int
	sample bool
	lay    layouts
}

func New() *Store {
	return &Store{byKey: map[string]*fsm.Machine{}, files: map[string]string{}, errs: map[string]string{}}
}

func (s *Store) remember(m *fsm.Machine) {
	m.Attach(s.src)
	if s.byKey[m.Key] == nil {
		s.order = append(s.order, m.Key)
	}
	s.byKey[m.Key] = m
}

// SetSource replaces the class index and links every loaded machine's actions to it.
func (s *Store) SetSource(idx map[string]string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.src = idx
	for _, m := range s.byKey {
		m.Attach(idx)
	}
	s.stamp++
}

// ShowSample loads the built-in example, listed until a real file is loaded.
func (s *Store) ShowSample(data []byte) error {
	m, err := fsm.Parse(data, SampleFile)
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.sample = true
	s.remember(m)
	s.stamp++
	return nil
}

// HideSample stops listing the built-in example.
func (s *Store) HideSample() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.sample {
		s.sample = false
		s.stamp++
	}
}

// Load parses a file that is new or changed. A broken save keeps the last good version and
// records the error; files that are not state machines are only reported when explicit.
func (s *Store) Load(path string, data []byte, explicit bool) {
	m, err := fsm.Parse(data, path)
	s.mu.Lock()
	defer s.mu.Unlock()
	old, had := s.files[path]
	if err != nil {
		if explicit || had && old != "" {
			s.errs[path] = err.Error()
		}
		s.files[path] = old
	} else {
		delete(s.errs, path)
		s.remember(m)
		s.files[path] = m.Key
	}
	s.stamp++
}

// Forget drops a file that is gone. Its machines stay reachable by key for open pages.
func (s *Store) Forget(path string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.files[path]; ok {
		delete(s.files, path)
		delete(s.errs, path)
		s.stamp++
	}
}

// Files lists the paths loaded with Load and not forgotten.
func (s *Store) Files() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	r := make([]string, 0, len(s.files))
	for p := range s.files {
		r = append(r, p)
	}
	sort.Strings(r)
	return r
}

// Errors returns the current load errors by path.
func (s *Store) Errors() map[string]string {
	s.mu.Lock()
	defer s.mu.Unlock()
	r := make(map[string]string, len(s.errs))
	for p, e := range s.errs {
		r[p] = e
	}
	return r
}

func (s *Store) get(k string) (*fsm.Machine, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if m := s.byKey[k]; m != nil {
		return m, nil
	}
	return nil, errors.New("that configuration is no longer loaded; open it again")
}

type entry struct {
	Key     string `json:"key"`
	ID      string `json:"id"`
	Version string `json:"version"`
	File    string `json:"file"`
}

func (s *Store) list() map[string]any {
	s.mu.Lock()
	defer s.mu.Unlock()
	l := []entry{}
	for p, k := range s.files {
		if m := s.byKey[k]; m != nil {
			l = append(l, entry{m.Key, m.ID, m.Version, p})
		}
	}
	if s.sample {
		for _, k := range s.order {
			if m := s.byKey[k]; m.File == SampleFile {
				l = append(l, entry{m.Key, m.ID, m.Version, "Built-in example"})
			}
		}
	}
	// Newest version first within an id, so that links to a child open the latest.
	num := func(v string) (n int) { fmt.Sscan(v, &n); return }
	sort.Slice(l, func(i, j int) bool {
		if l[i].ID != l[j].ID {
			return l[i].ID < l[j].ID
		}
		if a, b := num(l[i].Version), num(l[j].Version); a != b {
			return a > b
		}
		return l[i].File < l[j].File
	})
	errs := make(map[string]string, len(s.errs))
	for p, e := range s.errs {
		errs[p] = e
	}
	return map[string]any{"list": l, "stamp": s.stamp, "errors": errs, "sample": s.sample, "source": len(s.src)}
}

// Handle answers one /api request: route is the part after /api/, without the query.
// It returns the HTTP status and a JSON body.
func (s *Store) Handle(method, route string, q url.Values, body []byte) (int, []byte) {
	ok := func(v any) (int, []byte) {
		b, err := json.Marshal(v)
		if err != nil {
			return fail(500, err)
		}
		return 200, b
	}
	want := func(m string) bool { return method == m || m == "GET" && method == "HEAD" }
	switch {
	case route == "machines" && want("GET"):
		return ok(s.list())
	case route == "machine" && want("GET"):
		m, err := s.get(q.Get("key"))
		if err != nil {
			return fail(404, err)
		}
		return ok(m)
	case route == "open" && want("POST"):
		m, err := fsm.Parse(body, "")
		if err != nil {
			return fail(422, err)
		}
		s.mu.Lock()
		s.remember(m)
		s.mu.Unlock()
		return ok(m)
	case route == "paths" && want("GET"):
		m, err := s.get(q.Get("key"))
		if err != nil {
			return fail(404, err)
		}
		return ok(m.Paths(q.Get("from"), q.Get("to"), q.Get("common") == "true", 9))
	case route == "diff" && want("GET"):
		a, e1 := s.get(q.Get("a"))
		b, e2 := s.get(q.Get("b"))
		if e1 != nil || e2 != nil {
			return fail(404, errors.New("open both versions again"))
		}
		return ok(fsm.Compare(a, b))
	case route == "layout" && want("POST"):
		out, err := s.lay.run(body)
		if err != nil {
			return fail(422, err)
		}
		return 200, out
	case route == "machines" || route == "machine" || route == "open" || route == "paths" || route == "diff" || route == "layout":
		return fail(405, errors.New("method not allowed"))
	}
	return fail(404, errors.New("not found"))
}

func fail(code int, err error) (int, []byte) {
	b, _ := json.Marshal(map[string]string{"error": err.Error()})
	return code, b
}

// Layout runs the layout engine on an ELK JSON graph, without the cache.
// A panic inside the engine is returned as an error.
func Layout(graph []byte) (out []byte, err error) {
	defer func() {
		if r := recover(); r != nil {
			out, err = nil, fmt.Errorf("layout engine failed: %v", r)
		}
	}()
	return elk.LayoutJSON(graph)
}

// layouts caches results: the same view is laid out again on every visit.
type layouts struct {
	mu sync.Mutex
	m  map[[32]byte][]byte
}

func (l *layouts) run(graph []byte) ([]byte, error) {
	k := sha256.Sum256(graph)
	l.mu.Lock()
	out := l.m[k]
	l.mu.Unlock()
	if out != nil {
		return out, nil
	}
	out, err := Layout(graph)
	if err != nil {
		return nil, err
	}
	l.mu.Lock()
	if l.m == nil || len(l.m) > 200 {
		l.m = map[[32]byte][]byte{}
	}
	l.m[k] = out
	l.mu.Unlock()
	return out, nil
}
