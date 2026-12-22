# fsmx

Explore, check and explain JSON state machine configurations. One program, no installation, no internet access needed.

## Start

    fsmx path/to/configs                      # a file, or a folder with several machines and versions
    fsmx -src path/to/java/src path/to/configs  # also link actions to their classes

Your browser opens on http://127.0.0.1:7878. Files are reread when they change on disk. Without a path, it starts empty: open a file or a folder from the page.

To use it from other machines on a 192.168.x.x network, listen on this computer's address on that network:

    fsmx -addr 192.168.1.20:7878 path/to/configs

There is no login: anyone on that network can then read the loaded configurations. Other addresses, including 0.0.0.0, are refused.

## Hosted version

The same explorer also runs as a static page on GitHub Pages, with nothing to install. fsmx is compiled to WebAssembly and runs in the browser tab: the configurations you open are never uploaded, and the page's Content-Security-Policy blocks requests to any other site.

- **Open JSON → Open a folder** or **Choose files**, or drop files or folders on the page.
- In Chrome and Edge, opened files and folders reload when they change on disk, and **Reopen** brings back the last folder on your next visit. Firefox and Safari read files once: open them again after a change.
- **Link Java/Kotlin sources…** indexes a source folder in the browser. Give the folder's path on your computer to get working IntelliJ and VS Code links.
- The command line (`check`, `diff`, …) is only in the program.

Speed, measured in Chrome's engine on an i7-6820HQ against the native program:

| | Native | Hosted |
|---|---|---|
| Parse and check, 18 / 300 states | 0.5 / 9 ms | 1.3 / 23 ms |
| Layout, 18 / 300 / 1000 states | 3 / 75 / 315 ms | 6 / 110 / 500 ms |
| Download | | 1.1 MB (gzip), once |

Layouts run in background workers, so the page never freezes; a newer view cancels a layout still running. Very dense views (hundreds of arrows into the same few states, with *Tuck busy targets* off) can take tens of seconds.

## Command line

    fsmx check config.json              exit code 1 on errors; add -strict to fail on warnings too
    fsmx describe config.json STATE     what a state does and where it leads
    fsmx path config.json FROM TO       up to nine routes, shortest first
    fsmx diff old.json new.json         changes, ignoring key order and reordering
    fsmx fields config.json             every JSON field, and whether fsmx uses it
    fsmx mermaid config.json            Mermaid export

## How the format is read

- `transitions` use `source`; `commonTransitions` use `sourceList` and apply only to the states listed.
- A transition without a source is reported as an error and applied to nothing.
- `guard` / `guards` are supported by name, but were not in the samples this was built from. Check them with `fsmx fields`.
- The simulator applies `SetContextMapAction`, `StartChildAction` and the `Change…Status` actions as written in the JSON. It does not run Java code or evaluate guards. Order assumed: exit actions, transition actions, entry actions.
- "Status mismatch" compares `dossierStatus` with `ChangeDossierStatus*`, and `productStatus` with `ChangeProductDossierStatus*`.

## Build

Needs Go 1.27 or later. Dependencies are in `vendor/`, so it builds offline.

    go test ./... && go build -trimpath -ldflags="-s -w" .

The hosted version needs [TinyGo](https://tinygo.org) 0.45 or later and Node.js 22 or later for the tests:

    build/site.sh                                   # builds ./site
    python3 -m http.server -d site 8080             # try it on http://localhost:8080
    node build/conformance.mjs ./fsmx site/fsmx.wasm  # same answers as the program?
    TAGS=fsmxpanic OUT=/tmp/st build/site.sh && CHROME=google-chrome node build/browser-test.mjs /tmp/st

Every push to `main` runs these and publishes `site/` (`.github/workflows/pages.yml`).

## Code

    fsm/parse.go     JSON to model, line numbers, field inventory
    fsm/check.go     structural checks
    fsm/describe.go  plain-language descriptions; add wording for your action types in describeAction
    fsm/graph.go     paths, diff, Mermaid
    fsm/source.go    Java/Kotlin class index
    app/store.go     loaded configurations and every /api answer, shared by both versions
    server.go        local/LAN HTTP server and live reload
    cmd/fsmx-wasm    the same app.Store compiled for the browser
    web/index.html   the interface
    web/static       hosted version: workers, file access, WebAssembly loader
    build/           site build, conformance and browser tests

Layout uses github.com/d2lang/elk-go v0.3.2 (EPL-2.0); its licence files are in `vendor/`.
