//go:build wasm

// Command fsmx-wasm is fsmx for the browser: the same app.Store the local server uses,
// called from a Web Worker (web/static/worker.js) instead of over HTTP.
//
// Interface, all through linear memory:
//
//	fsmx_alloc(n) -> ptr   reserve n bytes for the next request and return where to write them
//	fsmx_call() -> status  run the request: "METHOD route?query\n" followed by the body
//	fsmx_out_ptr(), fsmx_out_len()   where the JSON answer is
//
// Build it with build/site.sh, which uses TinyGo.
package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/url"
	"strings"
	"unsafe"

	"fsmx/app"
	"fsmx/fsm"
)

// testPanic is set only in test builds (panic_route.go).
var testPanic func()

var (
	store = app.New()
	in    []byte
	out   []byte
)

func main() {}

//go:wasmexport fsmx_alloc
func alloc(n uint32) uint32 {
	// Reuse the buffer, but let a large one go once requests are small again.
	if uint64(cap(in)) < uint64(n) || cap(in) > 1<<20 && uint64(cap(in)) > 4*uint64(n) {
		in = make([]byte, max(n, 64))
	}
	in = in[:n]
	return uint32(uintptr(unsafe.Pointer(unsafe.SliceData(in[:cap(in)]))))
}

//go:wasmexport fsmx_out_ptr
func outPtr() uint32 {
	if cap(out) == 0 {
		return 0
	}
	return uint32(uintptr(unsafe.Pointer(unsafe.SliceData(out))))
}

//go:wasmexport fsmx_out_len
func outLen() uint32 { return uint32(len(out)) }

//go:wasmexport fsmx_call
func call() int32 {
	head, body, _ := bytes.Cut(in, []byte("\n"))
	method, target, _ := strings.Cut(string(head), " ")
	route, query, _ := strings.Cut(target, "?")
	q, _ := url.ParseQuery(query)
	code, b := handle(method, route, q, body)
	out = b
	return int32(code)
}

type file struct {
	Path string `json:"path"`
	Text string `json:"text"`
}

func handle(method, route string, q url.Values, body []byte) (int, []byte) {
	if method != "POST" {
		return store.Handle(method, route, q, body)
	}
	switch route {
	case "layout":
		// The page caches layouts itself, and each layout worker has its own memory,
		// which WebAssembly never gives back: so no second cache here.
		b, err := app.Layout(body)
		if err != nil {
			return bad(422, err)
		}
		return 200, b
	case "panic":
		if testPanic != nil {
			testPanic()
		}
	case "sample":
		if err := store.ShowSample(body); err != nil {
			return bad(422, err)
		}
		return 200, []byte("{}")
	case "load":
		// Files read by the page, new or changed. Loading any hides the example.
		var r struct {
			Files    []file `json:"files"`
			Explicit bool   `json:"explicit"`
		}
		if err := json.Unmarshal(body, &r); err != nil {
			return bad(400, err)
		}
		if len(r.Files) > 0 {
			store.HideSample()
		}
		for _, f := range r.Files {
			store.Load(f.Path, []byte(f.Text), r.Explicit)
		}
		return store.Handle("GET", "machines", nil, nil)
	case "forget":
		var r struct {
			Paths []string `json:"paths"`
		}
		if err := json.Unmarshal(body, &r); err != nil {
			return bad(400, err)
		}
		for _, p := range r.Paths {
			store.Forget(p)
		}
		return 200, []byte("{}")
	case "source":
		var r struct {
			Files []file `json:"files"`
		}
		if err := json.Unmarshal(body, &r); err != nil {
			return bad(400, err)
		}
		idx := map[string]string{}
		for _, f := range r.Files {
			fsm.IndexFile(idx, f.Path, []byte(f.Text))
		}
		store.SetSource(idx)
		b, _ := json.Marshal(map[string]int{"classes": len(idx)})
		return 200, b
	}
	return store.Handle(method, route, q, body)
}

func bad(code int, err error) (int, []byte) {
	if err == nil {
		err = errors.New("failed")
	}
	b, _ := json.Marshal(map[string]string{"error": err.Error()})
	return code, b
}
