# CLAUDE.md

This file provides guidance to Claude Code (claude.ai/code) when working with code in this repository.

## What this is

`fsmx` is a single Go binary that explores, checks and explains JSON state machine configurations (states, `transitions`, `commonTransitions`, entry/exit actions). It runs a local web UI (loopback or 192.168.x.x only) plus CLI subcommands (`check`, `describe`, `path`, `diff`, `fields`, `mermaid`). It must work offline with no installation: dependencies are vendored and the UI is embedded in the binary. `example.json` is only a test fixture (Go tests, conformance, browser test); nothing is preloaded.

The same UI is also published as a static GitHub Pages site ("hosted version"): the Go code is compiled to WebAssembly with TinyGo and runs in Web Workers, answering the exact same `/api` requests as the server.

## Commands

Requires Go 1.27+. Builds offline from `vendor/` (don't add dependencies that need network; if one is added, run `go mod vendor`).

    go test ./...                                   # Go tests (fsm/ and local_test.go)
    go test ./fsm -run TestPaths -v                 # one test
    go build -trimpath -ldflags="-s -w" .           # release build -> ./fsmx
    go run . example.json                           # UI on 127.0.0.1:7878 (falls back to a free port)
    go run . -no-open example.json                  # without opening a browser
    go run . check -strict example.json             # CLI checks; exit 1 on errors (warnings too with -strict)
    GOOS=wasip1 GOARCH=wasm go vet ./cmd/fsmx-wasm  # the wasm entry is excluded from host builds (//go:build wasm)

Hosted version (needs TinyGo 0.45+, Node 22+; locally TinyGo is in ~/.local/bin):

    build/site.sh                                       # -> ./site (~1 min)
    node build/conformance.mjs ./fsmx site/fsmx.wasm    # native server vs wasm: answers must be identical
    TAGS=fsmxpanic OUT=/tmp/st build/site.sh && CHROME=... node build/browser-test.mjs /tmp/st

On this machine the browser test needs `CHROME=~/.cache/ms-playwright/chromium_headless_shell-*/chrome-headless-shell-linux64/chrome-headless-shell` and a `FONTCONFIG_FILE` pointing at a config with at least one TTF font (there is no system fontconfig; headless Chrome aborts without it). CI (`.github/workflows/pages.yml`) runs all of the above and deploys `site/` on pushes to `main`.

Flags go after the subcommand (each subcommand gets its own `flag.FlagSet` in `main.go`).

## Architecture

**`fsm/` package — all domain logic, no I/O beyond `source.go`.** `fsm.Parse(data, file)` is the single entry point and runs a fixed pipeline: decode JSON keeping each element's line number and recording every field seen (`Fields` inventory, compared against the `known` map in `parse.go`) → `link()` connects states/transitions and creates `Missing` placeholder states for undeclared ids → `describe()` fills plain-language `Desc` on states, transitions and actions → `check()` produces `Checks` (level 0/1/2 = info/warn/error, each with `Items` pointing to a state `S` or transition index `T`). The resulting `*Machine` is already fully analysed and is serialised as-is to the browser, so JSON tags on the model types are the UI's API contract.

- Adding a new top-level/state/transition field means updating `known` in `parse.go`, otherwise `fsmx fields` reports it as NOT INTERPRETED.
- Human-readable wording for specific action types lives in `describeAction` (`describe.go`).
- `graph.go`: `Next`/`Paths` (k shortest routes; `common` flag controls whether `commonTransitions` are followed), `Compare` (diff that canonicalises raw JSON so key order and element reordering are ignored), `Mermaid`.
- `source.go`: `IndexSource` maps Java/Kotlin class names to `file:line`; `Machine.Attach` sets `Action.Src`.

**Format semantics that are easy to get wrong** (enforced in parse/check and tests): `transitions` use `source`; `commonTransitions` use `sourceList` and apply only to listed states; a transition with no source is an error and applies to nothing; `guard`/`guards` are read by name only; "status mismatch" compares `dossierStatus` with `ChangeDossierStatus*` actions and `productStatus` with `ChangeProductDossierStatus*`.

**`main.go`** — subcommand dispatch and `serve()`. Accepts only loopback or 192.168.0.0/16 listen addresses (`local()` in `server.go`; `0.0.0.0` and hostnames other than `localhost` are refused); without paths it starts empty and the page asks for a file.

**`app/store.go`** — transport-independent core shared by both builds. `Store` holds every machine ever loaded in `byKey` (key = hash of file path + content, so an old version stays addressable while the browser still refers to it), the path→key map, load errors, and `stamp`, which increments on any change and is how the UI detects live reload. `Load` keeps the last good version when a save is broken. `Handle(method, route, query, body) (status, json)` answers every `/api` route: `machines`, `machine`, `open` (POST raw JSON), `paths`, `diff`, `layout` (sha256-keyed cache; `app.Layout` recovers elk-go panics). Any change to an answer's shape affects both builds.

**`server.go`** — HTTP wrapper: `scan()` runs on each `GET /api/machines`, rereads only files whose mtime/size changed (walks folders for `*.json`, skipping `.git`, `node_modules`, `target`, `build`) and feeds `Store.Load`/`Forget`; `/api/{route}` delegates to `Store.Handle`. The `local()` check is applied to every request's `Host` header (with an `Origin` match) as DNS-rebinding/CSRF protection, so it must stay IP-literal based.

**`cmd/fsmx-wasm`** — the browser build of `app.Store` (`//go:build wasm`). Exports `fsmx_alloc/fsmx_call/fsmx_out_ptr/fsmx_out_len` via `//go:wasmexport`; requests are `"METHOD route?query\n"+body` in linear memory. Adds browser-only POST routes: `load` (files read by the page), `forget`, `source` (`fsm.IndexFile` on uploaded texts), and `layout` without the Go cache (the page caches). `panic_route.go` (`-tags fsmxpanic`) exists only for the crash-recovery test.

TinyGo build flags in `build/site.sh` were chosen by benchmark and are load-bearing: `-scheduler=none` (no goroutines anywhere, so no asyncify; this also means **`recover()` does not work** — a panic traps the instance), `-gc=boehm` (9× faster than the default GC on large layout heaps), `-opt=2`, and `-stack-size=8MB` (the default 64 KB overflows on ~1000-state layouts; it shows up as "memory access out of bounds"). Don't add goroutines to code reachable from `cmd/fsmx-wasm`.

**`web/fonts/`** — subsets of Inter ("fsmx Sans") and JetBrains Mono ("fsmx Mono"), OFL, embedded in the binary (served at `/fonts/`) and copied to the site. The page waits for them before laying out, because graph box widths are computed from JetBrains Mono's advance (`length*9.05` at 15px in `node()`, `*7.85` for 13px edge labels): changing the mono font or its size means changing those factors. Characters outside the subset fall back to a system font; re-subset with fonttools `pyftsubset` if the UI needs new glyphs.

**`web/index.html`** — the entire UI (vanilla JS, no build step, no external resources), embedded via `//go:embed` and also the hosted page (`build/site.sh` injects a CSP meta tag and `self.fsmxStatic=import('./static.js')`). All server access goes through `api()` and `elk.layout`; when `self.fsmxStatic` is set they go to `web/static/static.js` instead of `fetch`. Hooks for the hosted backend: `self.__fsmx` (show/toast/poll/…) and `self.fsmxS.add` for picked/dropped files. It builds the ELK graph client-side and POSTs it to `/api/layout`.

**`web/static/`** — hosted backend. `static.js`: compiles `fsmx.wasm` once and shares the Module with a store worker plus a pool of ≤2 layout workers (DOWN and RIGHT run in parallel; a layout with a newer render `job` tag terminates workers still busy with older ones; workers whose memory grows past 512 MB are replaced because wasm memory never shrinks); layout results cached by SHA-256; files/folders via File System Access API handles (re-read on every `machines` poll = live reload, remembered in IndexedDB for "Reopen") or plain `File`s elsewhere. `worker.js`: one instance; logs state-changing requests and, after a trap, re-instantiates and replays them (keys are content hashes, so they survive). `runtime.js`: minimal WASI preview 1 host + request wrapper, also used by the Node tests. `__V__` in these files is replaced with a content hash at build time for cache busting. The step-through **simulator is implemented here in JS** (`apply()`), not in Go: it applies `SetContextMapAction`, `StartChildAction` and `Change…Status` actions as written, does not evaluate guards or run Java, and assumes order exit → transition → entry actions. Changes to action semantics may need updating in both `describe.go` and `index.html`.

## Tests

`local_test.go` covers `local()`. `build/conformance.mjs` and `build/browser-test.mjs` cover the hosted version (see Commands). `fsm/fsm_test.go` uses small inline JSON configs (e.g. the `broken` fixture exercising most checks) with helpers `parse(t, json)` and `found(m, checkTitle)`, which returns the comma-joined item texts of a check by its title. Check titles are therefore part of what tests assert on.
